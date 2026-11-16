package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"al.essio.dev/pkg/shellescape"
	logging "github.com/KonishchevDmitry/go-easy-logging"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
	"github.com/samber/mo"

	"github.com/KonishchevDmitry/feedsd/internal/util"
	"github.com/KonishchevDmitry/feedsd/pkg/rss"
)

const (
	screenWidth, screenHeight     = 1728, 1117
	viewportWidth, viewportHeight = 1664, 992
)

func Configure(ctx context.Context, opts ...Option) (retCtx context.Context, _ func(), retErr error) {
	if _, ok := getConfigurationContext(ctx); ok || chromedp.FromContext(ctx) != nil {
		return ctx, nil, errors.New("an attempt to configure browser when it's already configured")
	}

	logging.L(ctx).Debugf("Configuring the browser...")

	options, err := getOptions(opts)
	if err != nil {
		return ctx, nil, err
	}

	var closers []func()
	stop := func() {
		if len(closers) != 0 {
			logging.L(ctx).Debugf("Stopping the browser...")
			for _, close := range slices.Backward(closers) {
				close()
			}
			logging.L(ctx).Debugf("The browser has stopped.")
		}
	}
	defer func() {
		if retErr != nil {
			stop()
		}
	}()

	var (
		allocatorContext context.Context
		cancelAllocator  func()
	)

	if remoteURL, ok := options.remoteURL.Get(); ok {
		allocatorContext, cancelAllocator = remote.NewAllocator(ctx, remoteURL)
	} else {
		allocatorContext, cancelAllocator, err = configureExecAllocator(ctx, options)
		if err != nil {
			return ctx, nil, err
		}
	}
	closers = append(closers, cancelAllocator)

	browserOptions := []chromedp.ContextOption{
		chromedp.WithLogf(func(format string, args ...any) {
			logging.L(ctx).Debugf("Browser: "+format, args...)
		}),
	}

	browserCtx, cancelBrowser := chromedp.NewContext(allocatorContext, browserOptions...)
	closers = append(closers, cancelBrowser)

	userAgent, err := chromedp.Run(browserCtx, chromedp.Evaluate[string]("navigator.userAgent"))
	if err != nil {
		return ctx, nil, err
	}

	requiredBrowserName := "Chrome"
	if match := userAgentRe.FindStringSubmatch(userAgent); len(match) != 0 &&
		match[2] == "Headless"+requiredBrowserName && options.remoteURL.IsAbsent() {
		// User-Agent can be easily set via emulation.SetUserAgentOverride(), but it drops all Sec-Ch-Ua* headers and
		// potentially some other fields which may trigger bot detection algorithms. So we use less convenient, but more
		// safe approach by restarting the browser with the desired User-Agent.
		logging.L(ctx).Debugf("Restarting the browser with non-headless User-Agent...")
		userAgent = fmt.Sprintf("%s%s%s", match[1], requiredBrowserName, match[3])

		stop()
		closers = nil

		allocatorContext, cancelAllocator, err = configureExecAllocator(ctx, options, chromedp.UserAgent(userAgent))
		if err != nil {
			return ctx, nil, err
		}
		closers = append(closers, cancelAllocator)

		browserCtx, cancelBrowser = chromedp.NewContext(allocatorContext, browserOptions...)
		closers = append(closers, cancelBrowser)
	} else if len(match) == 0 || match[2] != requiredBrowserName {
		return ctx, nil, fmt.Errorf("the browser has an unexpected User-Agent: %q", userAgent)
	}

	// [ Start the browser ], connect to it and initialize the context
	if err := chromedp.Do(browserCtx); err != nil {
		return ctx, nil, err
	}
	closers = append(closers, func() {
		// chromedp has a bug due to which chromedp.Cancel() shouldn't be used for partially initialized context (we may
		// get a panic if browser has failed to start).
		if err := chromedp.Cancel(browserCtx); err != nil {
			logging.L(ctx).Errorf("Failed to gracefully shutdown the browser: %s.", err)
		}
	})

	browserCtx = context.WithValue(browserCtx, contextKey{}, &configurationContext{
		headful: options.remoteURL.IsPresent() || options.headful,
	})

	if actualUserAgent, err := getUserAgent(browserCtx); err != nil {
		return ctx, nil, err
	} else if actualUserAgent != userAgent {
		return ctx, nil, fmt.Errorf(
			"browser misconfiguration: it uses %q User-Agent when %q is expected",
			actualUserAgent, userAgent)
	}

	return browserCtx, stop, nil
}

type Response struct {
	URL         string
	StatusCode  int
	StatusText  string
	ContentType string
	Body        string
}

func Get(ctx context.Context, url *url.URL, opts ...QueryOption) (*Response, error) {
	configurationContext, _ := getConfigurationContext(ctx)
	if browserContext := chromedp.FromContext(ctx); browserContext == nil || browserContext.Browser == nil || configurationContext == nil {
		return nil, errors.New("the browser is not configured")
	}

	var options queryOptions
	for _, opt := range opts {
		opt(&options)
	}

	// We need to create a child context to be able to use browser concurrently
	ctx, cancel := chromedp.NewContext(ctx)
	defer cancel()

	// Please note: we shouldn't try too hard to emulate a real browser here: it has too many various exposed details
	// which will be too hard to emulate properly.
	//
	// It turns out to be even harder than it could be, because by overriding some option you may actually reset some
	// others. For example, emulation.SetUserAgentOverride() drops Sec-Ch-Ua* headers which may trigger bot detection
	// algorithms.
	//
	// Moreover, these parameters sometimes very non-obviously tied to each other in terms of browser fingerprinting.
	// For example https://fingerprint-scan.com/ has increased my bot risk score from to 20 to 80 when I just tried to
	// set Accept-Language property to some real value.
	//
	// So it's better to use headful browser in VM instead of suffering with headless (especially with docker variant)
	// if headless browser with basic tweaks doesn't serve our needs.
	if !configurationContext.headful {
		if _, err := chromedp.Call(ctx, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width:  viewportWidth,
			Height: viewportHeight,

			ScreenWidth:  screenWidth,
			ScreenHeight: screenHeight,

			// Some sites use smaller images on non-high DPI displays, so report ourselves as high DPI
			DeviceScaleFactor: 2,
		}); err != nil {
			return nil, err
		}
	}

	response, err := chromedp.Run(ctx, chromedp.NavigateResponse(url.String()))
	if err != nil {
		return nil, err
	}

	actions := []chromedp.Action[chromedp.Void]{chromedp.WaitVisible(chromedp.CSS("body"))}
	if duration := options.sleep; duration != 0 {
		actions = append(actions,
			chromedp.Sleep(duration),
			chromedp.WaitVisible(chromedp.CSS("body")))
	}
	if err := chromedp.Do(ctx, actions...); err != nil {
		return nil, err
	}

	// At this time this simple method of getting non-HTML body works good for us, but if there will be some problems
	// in the future, we should try more complex method:
	// https://github.com/chromedp/examples/blob/a363975bc138e67550290738cbf046ae10056c7c/download_image/main.go
	body, err := chromedp.Run(ctx, chromedp.Evaluate[string]("document.body.innerText"))
	if err != nil {
		return nil, err
	}

	html, err := chromedp.Run(ctx, chromedp.OuterHTML(chromedp.CSS("html")))
	if err != nil {
		return nil, err
	}

	if path, ok := options.screenshot.Get(); ok {
		screenshot, err := chromedp.Run(ctx, chromedp.FullScreenshot(100))
		if err != nil {
			return nil, err
		}

		if err = os.WriteFile(path, screenshot, 0600); err != nil {
			return nil, err
		}
	}

	var contentType string
	for name, value := range response.Headers {
		if strings.ToLower(name) == "content-type" {
			if value, ok := value.(string); ok {
				contentType = value
				break
			}
		}
	}
	if contentType == "" {
		return nil, errors.New("the server returned a response without Content-Type")
	}

	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, fmt.Errorf("the server returned an invalid Content-Type: %q", contentType)
	}

	if mediaType == "text/html" {
		body = html
	} else if slices.Contains(rss.PossibleContentTypes, contentType) {
		prefix := "This XML file does not appear to have any style information associated with it. The document tree is shown below."
		if trimmed := strings.TrimLeftFunc(body, unicode.IsSpace); strings.HasPrefix(trimmed, prefix) {
			body = strings.TrimLeftFunc(trimmed[len(prefix):], unicode.IsSpace)
		}
	}

	result := &Response{
		URL:         response.URL,
		StatusCode:  int(response.Status),
		StatusText:  response.StatusText,
		ContentType: contentType,
		Body:        body,
	}

	if modifyResponse, ok := options.modifyResponse.Get(); ok {
		modifyResponse(result)
	}

	return result, nil
}

func configureExecAllocator(
	ctx context.Context, options options, execOptions ...chromedp.ExecAllocatorOption,
) (_ context.Context, _ func(), retErr error) {
	var closers []func()
	close := func() {
		for _, close := range slices.Backward(closers) {
			close()
		}
	}
	defer func() {
		if retErr != nil {
			close()
		}
	}()

	userDataDir, removeUserDataDir, err := getUserDataDir(options.persistentData)
	if err != nil {
		return ctx, nil, err
	}
	closers = append(closers, func() {
		removeUserDataDir(ctx)
	})

	// See https://peter.sh/experiments/chromium-command-line-switches/ for option docs.
	//
	// Bot detection tools:
	// * https://fingerprint-scan.com/
	// * https://bot.sannysoft.com/
	//
	// Don't use flag wrappers, because they may implicitly enable other flags (like chromedp.Headless does).
	allocatorOptions := []chromedp.ExecAllocatorOption{
		// A subset of chromedp.DefaultExecAllocatorOptions which may be actual for us

		chromedp.Flag("no-first-run", true),
		chromedp.Flag("disable-breakpad", true),
		chromedp.Flag("metrics-recording-only", true),
		chromedp.Flag("no-default-browser-check", true),

		chromedp.Flag("mute-audio", true),
		chromedp.Flag("disable-background-networking", true),

		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-default-apps", true),

		chromedp.Flag("safebrowsing-disable-auto-update", true),
		chromedp.Flag("disable-client-side-phishing-detection", true),

		chromedp.Flag("disable-hang-monitor", true),
		chromedp.Flag("disable-renderer-backgrounding", true),
		chromedp.Flag("disable-ipc-flooding-protection", true),
		chromedp.Flag("disable-background-timer-throttling", true),
		chromedp.Flag("disable-backgrounding-occluded-windows", true),

		chromedp.Flag("disable-features", "site-per-process,Translate"),
		chromedp.Flag("enable-features", "NetworkService,NetworkServiceInProcess"),

		chromedp.Flag("use-mock-keychain", true),

		// Our customizations

		chromedp.Flag("user-data-dir", userDataDir),

		chromedp.Flag("headless", !options.headful),
		chromedp.Flag("start-maximized", options.headful),

		// https://developer.mozilla.org/en-US/docs/Web/API/Navigator/webdriver
		chromedp.Flag("disable-blink-features", "AutomationControlled"),

		chromedp.ModifyCmdFunc(func(cmd *exec.Cmd) {
			logging.L(ctx).Debugf("Starting the browser: %s", shellescape.QuoteCommand(
				append([]string{cmd.Path}, cmd.Args[1:]...)))
		}),

		// During OS startup system disk is overloaded and browser may start longer than the default timeout
		chromedp.WSURLReadTimeout(time.Minute),
	}
	if util.IsContainer() {
		allocatorOptions = append(allocatorOptions,
			chromedp.Flag("no-sandbox", true),
			chromedp.Flag("use-gl", "angle"),
			chromedp.Flag("use-angle", "swiftshader"),
		)
	}
	allocatorOptions = append(allocatorOptions, execOptions...)

	allocatorContext, cancelAllocator := chromedp.NewExecAllocator(ctx, allocatorOptions...)
	closers = append(closers, cancelAllocator)

	return allocatorContext, close, nil
}

func getUserDataDir(persistent mo.Option[string]) (string, func(ctx context.Context), error) {
	if daemonName, ok := persistent.Get(); ok {
		path, err := getPersistentUserDataDir(daemonName)
		if err != nil {
			return "", nil, err
		}
		return path, func(ctx context.Context) {}, nil
	}

	dataDir, err := os.MkdirTemp("/var/tmp", "feedsd-browser-*")
	if err != nil {
		return "", nil, err
	}

	return dataDir, func(ctx context.Context) {
		// chromedp fails to wait for all browser processes termination, so they can still exist and write to the directory
		// (see https://github.com/chromedp/chromedp/blob/422fa06290cda228e5712bdda55fbf7a0f6c8466/allocate.go#L227),
		// so try to workaround the issue.

		var attempt int

		for {
			attempt++

			if err := os.RemoveAll(dataDir); err != nil {
				message := fmt.Sprintf("Failed to delete browser data directory %q: %s.", dataDir, err)

				var errno syscall.Errno
				if errors.As(err, &errno) && errno == syscall.ENOTEMPTY && attempt < 10 {
					logging.L(ctx).Debugf("%s Retrying...", message)
					continue
				}

				logging.L(ctx).Error(message)
			}

			break
		}
	}, nil
}

// Please note that Chrome has tricky rules for deriving cache directory path from user data path.
//
// See https://chromium.googlesource.com/chromium/src/+/main/docs/user_data_dir.md for details.
func getPersistentUserDataDir(daemonName string) (string, error) {
	basePath := "/var/lib"

	if runtime.GOOS == "darwin" {
		homePath, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		basePath = filepath.Join(homePath, ".cache")
	}

	return filepath.Join(basePath, fmt.Sprintf("%s-browser", daemonName)), nil
}

var userAgentRe = regexp.MustCompile(
	`^(Mozilla/[^ ]+ \([^)]+\) AppleWebKit/[^ ]+ \(KHTML, like Gecko\) )([^ ]+)(/[^ ]+ Safari/[^ ]+)$`)

func getUserAgent(ctx context.Context) (_ string, retErr error) {
	var serverChan chan error
	defer func() {
		if serverChan != nil {
			if err := <-serverChan; err != nil && retErr == nil {
				retErr = fmt.Errorf("test HTTP server has crashed: %w", err)
			}
		}
	}()

	server := http.Server{ //nolint:gosec
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, r.Header.Get("User-Agent")) //nolint:gosec
		}),
	}
	defer func() {
		if err := server.Close(); err != nil && retErr == nil {
			retErr = fmt.Errorf("failed to close test HTTP server: %w", err)
		}
	}()

	socket, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return "", err
	}
	url := url.URL{
		Scheme: "http",
		Host:   socket.Addr().String(),
		Path:   "/",
	}
	serverChan = make(chan error)
	go func() {
		err := server.Serve(socket)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serverChan <- err
	}()

	response, err := Get(ctx, &url)
	if err != nil {
		return "", err
	} else if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf(
			"failed to check browser User-Agent: the server returned %d %s",
			response.StatusCode, response.StatusText)
	}

	return response.Body, nil
}

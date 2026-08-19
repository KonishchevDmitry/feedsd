package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	logging "github.com/KonishchevDmitry/go-easy-logging"

	"github.com/KonishchevDmitry/feedsd/pkg/browser"
)

func fetch[T any](
	ctx context.Context, url *url.URL, allowedMediaTypes []string,
	parser func(body io.Reader, ignoreCharset bool) (T, error),
	opts ...Option,
) (_ T, retErr error) {
	var zero T
	defer func() {
		if retErr != nil {
			retErr = fmt.Errorf("failed to fetch %s: %w", url, retErr)
		}
	}()

	var options options
	for _, opt := range opts {
		opt(&options)
	}

	if err := options.validate(); err != nil {
		return zero, err
	}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	fetchCtx, err := getContext(ctx)
	if err != nil {
		return zero, err
	}

	logging.L(ctx).Debugf("Fetching %s (emulate browser = %v)...", url, options.emulateBrowser.IsPresent())

	var (
		ignoreCharset bool
		response      *fetchResult
		startTime     = time.Now()
	)
	if queryOptions, ok := options.emulateBrowser.Get(); ok {
		ignoreCharset = true // Browser does all the decoding for us, but doesn't change HTML/XML charset attribute values
		response, err = browserFetch(ctx, url, queryOptions...)
	} else {
		response, err = httpClientFetch(ctx, url, options.emulateUserAgent)
	}
	fetchCtx.duration.Observe(time.Since(startTime).Seconds())
	if err != nil {
		return zero, err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			logging.L(ctx).Errorf("Failed to close HTTP client body: %s.", err)
		}
	}()

	if statusCode := response.StatusCode; statusCode != http.StatusOK {
		err := error(newHTTPStatusError(statusCode, "the server returned an error: %s", response.StatusText))
		if statusCode >= 500 && statusCode < 600 {
			err = makeTemporaryError(err)
		}
		return zero, err
	}

	if err := checkContentType(response.ContentType, allowedMediaTypes); err != nil {
		return zero, err
	}

	return parser(bodyReader{body: response.Body}, ignoreCharset)
}

type fetchResult struct {
	StatusCode  int
	StatusText  string
	ContentType string
	Body        io.ReadCloser
}

func httpClientFetch(ctx context.Context, url *url.URL, emulateUserAgent bool) (*fetchResult, error) {
	client := http.Client{}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url.String(), nil)
	if err != nil {
		return nil, err
	}

	userAgent := "github.com/KonishchevDmitry/feedsd"
	if emulateUserAgent {
		// Sites with anti-bot or anti-DDoS protection may have restrictions even for RSS feeds. Some of them reject
		// unknown user agents.
		userAgent = "curl/8.7.1"
	}
	request.Header.Add("User-Agent", userAgent)

	response, err := client.Do(request) //nolint:bodyclose
	if err != nil {
		return nil, makeTemporaryError(err)
	}

	return &fetchResult{
		StatusCode:  response.StatusCode,
		StatusText:  response.Status,
		ContentType: response.Header.Get("Content-Type"),
		Body:        response.Body,
	}, nil
}

func browserFetch(ctx context.Context, url *url.URL, options ...browser.QueryOption) (*fetchResult, error) {
	response, err := browser.Get(ctx, url, options...)
	if err != nil {
		return nil, makeTemporaryError(err)
	}

	return &fetchResult{
		StatusCode:  response.StatusCode,
		StatusText:  response.StatusText,
		ContentType: response.ContentType,
		Body:        io.NopCloser(strings.NewReader(response.Body)),
	}, nil
}

type bodyReader struct {
	body io.Reader
}

var _ io.Reader = bodyReader{}

func (r bodyReader) Read(buf []byte) (int, error) {
	n, err := r.body.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		err = makeTemporaryError(err)
	}
	return n, err
}

func checkContentType(contentType string, allowedMediaTypes []string) error {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return fmt.Errorf("got an invalid Content-Type: %w", err)
	}

	if !slices.Contains(allowedMediaTypes, mediaType) {
		return fmt.Errorf("got an invalid Content-Type (%s)", mediaType)
	}

	return nil
}

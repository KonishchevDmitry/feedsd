package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	logging "github.com/KonishchevDmitry/go-easy-logging"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/cdp/jsonv2"
	"github.com/chromedp/cdproto/systeminfo"
	"github.com/chromedp/chromedp"
)

var hardwareRendererRe = regexp.MustCompile(`^Google Inc\. \((AMD|Apple|NVIDIA)\)$`)

// This check is for the following reasons:
// - When GPU is available, we should use it, because it significantly decreases CPU load.
// - When GPU is not available, we should properly emulate it to look like a real browser.
func checkGLRenderer(ctx context.Context, allowSoftwareRendering bool) error {
	var gpu *systeminfo.GPUInfo
	if info, err := chromedp.CallBrowser(ctx, systeminfo.GetInfo, cdp.Empty{}); err != nil {
		return err
	} else if info.GPU == nil {
		return errors.New("the browser doesn't return GPU info")
	} else {
		gpu = info.GPU
	}

	var auxAttributes, featureStatus map[string]any
	for _, field := range []struct {
		raw jsonv2.Value
		out *map[string]any
	}{
		{gpu.AuxAttributes, &auxAttributes},
		{gpu.FeatureStatus, &featureStatus},
	} {
		if len(field.raw) != 0 {
			if err := json.Unmarshal([]byte(field.raw), field.out); err != nil {
				return err
			}
		}
	}

	unexpectedConfiguration := func() error {
		dump, err := json.MarshalIndent(map[string]any{
			"auxAttributes": auxAttributes,
			"featureStatus": featureStatus,
		}, "", "  ")
		if err != nil {
			return err
		}
		return fmt.Errorf("the browser has an unexpected GL renderer configuration: %s", dump)
	}

	vendor, vendorOK := auxAttributes["glVendor"].(string)
	renderer, rendererOK := auxAttributes["glRenderer"].(string)
	if !vendorOK || !rendererOK {
		return unexpectedConfiguration()
	}

	if !allowSoftwareRendering {
		if !hardwareRendererRe.MatchString(vendor) {
			return unexpectedConfiguration()
		}

		for _, feature := range []string{"video_decode", "video_encode", "webgpu"} {
			if featureStatus[feature] != "enabled" {
				return unexpectedConfiguration()
			}
		}
	}

	for _, feature := range []string{"2d_canvas", "gpu_compositing", "rasterization", "webgl"} {
		if featureStatus[feature] != "enabled" {
			return unexpectedConfiguration()
		}
	}

	logging.L(ctx).Debugf("The browser uses the following GL renderer: %s.", renderer)
	return nil
}

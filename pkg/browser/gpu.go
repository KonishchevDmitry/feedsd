package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/KonishchevDmitry/feedsd/internal/util"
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
		return fmt.Errorf(
			"the browser has an unexpected GL renderer configuration (allow software renderering = %v): %s",
			allowSoftwareRendering, dump)
	}

	// Please note that site actually can obtain these values through WebGL extension and determine that the browser is
	// running without GPU acceleration (https://developer.mozilla.org/en-US/docs/Web/API/WEBGL_debug_renderer_info).
	vendor, _ := auxAttributes["glVendor"].(string)
	renderer, _ := auxAttributes["glRenderer"].(string)
	if vendor == "" || renderer == "" {
		return unexpectedConfiguration()
	}
	logging.L(ctx).Debugf("The browser uses the following GL renderer: %s.", renderer)

	if !allowSoftwareRendering {
		if !hardwareRendererRe.MatchString(vendor) {
			return unexpectedConfiguration()
		}

		expectedFeatures := []string{"2d_canvas", "gpu_compositing", "rasterization", "webgl", "webgpu"}
		if !util.IsContainer() {
			// https://github.com/chromedp/docker-headless-shell builds without VA-API support, so don't check them now
			expectedFeatures = append(expectedFeatures, "video_decode", "video_encode")
		}

		for _, feature := range expectedFeatures {
			if featureStatus[feature] != "enabled" {
				return unexpectedConfiguration()
			}
		}
	}

	if webGLStatus, err := chromedp.Run(ctx, chromedp.Evaluate[string](`(() => {
		try {
			const canvas = document.createElement("canvas");
			canvas.width = canvas.height = 1;

			const gl = canvas.getContext("webgl");
			if (!gl) {
				return "unable to create a WebGL context";
			}

			gl.clearColor(1, 0, 0, 1);
			gl.clear(gl.COLOR_BUFFER_BIT);

			const pixel = new Uint8Array(4);
			gl.readPixels(0, 0, 1, 1, gl.RGBA, gl.UNSIGNED_BYTE, pixel);
			if (pixel[0] !== 255 || pixel[1] !== 0 || pixel[2] !== 0 || pixel[3] !== 255) {
				return "unexpected pixel color: " + pixel.join(", ");
			}

			return "OK";
		} catch (error) {
			return "JavaScript error: " + error;
		}
	})()`)); err != nil {
		return fmt.Errorf("failed to check WebGL rendering: %w", err)
	} else if webGLStatus != "OK" {
		return fmt.Errorf("the browser failed the WebGL rendering check: %s", webGLStatus)
	}

	return nil
}

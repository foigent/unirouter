package endpointprotocol

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

func TestGLMOCRRequestCorrelationUsesOnlyOwnedNativeIDs(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewGray(image.Rect(0, 0, 516, 106))); err != nil {
		t.Fatal(err)
	}
	wire, err := DeepSeekOCRProbeBody(GLMOCR, pngBytes.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ id, correlation string }{
		{"op_" + strings.Repeat("a", 32), "op_" + strings.Repeat("a", 32)},
		{"mediajob_" + strings.Repeat("b", 32), "mediajob_" + strings.Repeat("b", 32)},
		{"legacy-external-project-label", ""},
		{"op_" + strings.Repeat("a", 31), ""},
		{"op_" + strings.Repeat("z", 32), ""},
		{"", ""},
	}
	for _, tc := range cases {
		req, binding, err := (glmOCRProfile{}).BuildRequest(context.Background(), BuildInput{
			BaseURL: GLMChinaMediaOrigin, RequestID: tc.id, APIKey: "only-synthetic", MappedModel: GLMOCR, RequestedModel: GLMOCR, Body: wire,
		})
		if err != nil {
			t.Fatal(err)
		}
		var sent struct {
			Model               string
			RequestID           string `json:"request_id"`
			File                string
			ReturnCropImages    *bool `json:"return_crop_images"`
			LayoutVisualization *bool `json:"need_layout_visualization"`
		}
		if err := json.NewDecoder(req.Body).Decode(&sent); err != nil {
			t.Fatal(err)
		}
		if sent.RequestID != tc.correlation || sent.Model != GLMOCR ||
			!strings.HasPrefix(sent.File, "data:image/png;base64,") ||
			sent.ReturnCropImages == nil || *sent.ReturnCropImages ||
			sent.LayoutVisualization == nil || *sent.LayoutVisualization {
			t.Fatalf("provider wire changed unexpectedly for %q: correlation=%q", tc.id, sent.RequestID)
		}
		if _, err := (glmOCRProfile{}).ParseResponse(context.Background(), binding, http.StatusBadRequest,
			[]byte(`{"error":{"message":"synthetic refusal with no provider code"}}`)); err == nil {
			t.Fatal("provider 400 must remain a failure")
		}
	}
}

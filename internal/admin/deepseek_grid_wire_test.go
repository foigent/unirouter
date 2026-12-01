package admin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	publication "github.com/uniroute/unirouter/internal/modelcapabilitypublication"
	qualification "github.com/uniroute/unirouter/internal/modelcapabilityqualification"
	"github.com/uniroute/unirouter/internal/modelprofile"
)

func TestDeepSeekGridNativeSendLibJPEG(t *testing.T) {
	decoder := os.Getenv("UR_TEST_DJPEG")
	if decoder == "" {
		t.Skip("set UR_TEST_DJPEG to the independent libjpeg-turbo djpeg binary")
	}
	h, snapshot, _ := currentInlineCapabilityProbeFixture(t, modelprofile.CapabilityVision)
	raw, err := os.ReadFile("../../capability-bundles/deepseek-flash-inline-jpeg-clear-grid.json")
	require.NoError(t, err)
	require.NoError(t, qualification.ValidateBundleSource(raw))
	bundle, err := publication.DecodeBundleV2(raw)
	require.NoError(t, err)
	require.Len(t, bundle.BindingDelta, 1)
	require.Empty(t, bundle.Definitions)
	require.Equal(t, qualification.ChatInlineJPEGDeepSeek128Version, bundle.SelectorDelta[0].ExpectedPredecessor.ProbeContractVersion)
	snapshot.ProbeContractVersion = bundle.BindingDelta[0].ProbeContractVersion
	old := snapshot.DataBinding
	old.ProbeContractVersion = snapshot.ProbeContractVersion
	snapshot.DataBinding, err = qualification.BindDefinition(old, snapshot.Definition)
	require.NoError(t, err)
	for row := range 12 {
		posts := 0
		h.SetModelDeploymentProbeHTTPDoer(canonicalOperationProbeDoerFunc(func(req *http.Request) (*http.Response, error) {
			posts++
			require.Nil(t, req.GetBody)
			require.Equal(t, http.MethodPost, req.Method)
			require.Equal(t, "https://api.deepseek.com/chat/completions", req.URL.String())
			var wire struct {
				Model    string `json:"model"`
				Max      int    `json:"max_tokens"`
				Messages []struct {
					Content []struct {
						Text  string `json:"text"`
						Image struct {
							URL string `json:"url"`
						} `json:"image_url"`
					} `json:"content"`
				} `json:"messages"`
			}
			require.NoError(t, json.NewDecoder(req.Body).Decode(&wire))
			require.Equal(t, "deepseek-flash", wire.Model)
			require.Equal(t, 128, wire.Max)
			require.Len(t, wire.Messages, 1)
			parts := wire.Messages[0].Content
			require.Len(t, parts, 2)
			require.Equal(t, qualification.InlineJPEGChallengeQuestion, parts[0].Text)
			encoded, ok := strings.CutPrefix(parts[1].Image.URL, "data:image/jpeg;base64,")
			require.True(t, ok)
			jpg, e := base64.StdEncoding.DecodeString(encoded)
			require.NoError(t, e)
			cmd := exec.CommandContext(t.Context(), decoder, "-pnm")
			cmd.Stdin = bytes.NewReader(jpg)
			pnm, e := cmd.Output()
			require.NoError(t, e)
			pixels, ok := bytes.CutPrefix(pnm, []byte("P6\n144 96\n255\n"))
			require.True(t, ok)
			require.Len(t, pixels, 144*96*3)
			color := func(x, y int) []byte {
				offset := (y*144 + x) * 3
				return pixels[offset : offset+3]
			}
			// Independent decoder and nearest-color distance rather than the
			// transport gate's component thresholds.
			palette := [][3]byte{{255, 0, 0}, {0, 200, 0}, {0, 0, 255}, {255, 230, 0}}
			var answer [6]byte
			for i := range answer {
				center := color(i%3*48+24, i/3*48+24)
				min := 1 << 20
				for j, entries := range palette {
					distance := 0
					for k, value := range entries {
						delta := int(center[k]) - int(value)
						distance += delta * delta
					}
					if distance < min {
						answer[i], min = '1'+byte(j), distance
					}
				}
				require.Less(t, min, 64)
			}
			for _, xy := range [][2]int{{48, 24}, {96, 24}, {48, 72}, {96, 72}, {24, 48}, {72, 48}, {120, 48}} {
				for _, v := range color(xy[0], xy[1]) {
					require.InDelta(t, 128, v, 24)
				}
			}
			if row%2 == 1 {
				answer[0] = '1' + (answer[0]-'1'+1)%4
			}
			response := fmt.Sprintf(`{"model":"deepseek-flash","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":100,"completion_tokens":4,"total_tokens":104,"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":100}}`, string(answer[:]))
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(response))}, nil
		}))
		result := h.executeModelCapabilityProbe(t.Context(), snapshot, "synthetic-libjpeg-wire")
		require.Equal(t, 1, posts)
		require.NotNil(t, result.VisionWire)
		require.True(t, result.VisionWire.DecodedMatch)
		require.Equal(t, row%2 == 0, result.ContractSuccess)
		require.NotNil(t, result.VisionMatchedCells)
		require.Equal(t, 6-row%2, *result.VisionMatchedCells)
	}
}

package modelcapabilityqualification

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	publication "github.com/uniroute/unirouter/internal/modelcapabilitypublication"
	"github.com/uniroute/unirouter/internal/modelprofile"
)

func TestDefaultNonstreamProbeDoesNotPromoteOtherCapabilities(t *testing.T) {
	readBundle := func(t *testing.T, name string) publication.BundleV2 {
		t.Helper()
		raw, err := os.ReadFile("../../capability-bundles/" + name + ".json")
		require.NoError(t, err)
		bundle, err := publication.DecodeBundleV2(raw)
		require.NoError(t, err)
		return bundle
	}
	for _, test := range []struct {
		base, patch, toggle, effort, output string
		split                               bool
	}{
		{"deepseek-flash-inline-jpeg", "deepseek-flash-default-effort-nonstream", "enabled", "high", "max_tokens", false},
		{"minimax-m31-flash-paygo-chat-core", "minimax-m31-flash-default-reasoning-nonstream", "adaptive", "max", "max_completion_tokens", true},
	} {
		t.Run(test.patch, func(t *testing.T) {
			prior, next := readBundle(t, test.base), readBundle(t, test.patch)
			require.Empty(t, next.Definitions)
			require.Len(t, next.BindingDelta, 1)
			require.Len(t, next.SelectorDelta, 1)
			def, err := modelprofile.DecodeDefinition(prior.Definitions[0])
			require.NoError(t, err)
			cell := next.BindingDelta[0]
			require.Equal(t, def.Digest(), cell.ProfileDefinitionDigest)
			require.Equal(t, modelprofile.DefaultChatReasoningCapability(def.Profile()), cell.CapabilityID)
			b := Binding{OperationID: cell.OperationID, CapabilityID: cell.CapabilityID, ExecutionProfileID: cell.ExecutionProfileID, ExecutionProfileVersion: cell.ExecutionProfileVersion,
				ProtocolProfileID: cell.ProtocolProfileID, ProtocolProfileVersion: cell.ProtocolProfileVersion, ProbeContractID: cell.ProbeContractID, ProbeContractVersion: cell.ProbeContractVersion,
				ExpectedProvider: cell.ExpectedProvider, ExpectedUpstreamModel: cell.ExpectedUpstreamModel, PublicPath: cell.PublicPath}
			binding, err := BindDefinition(b, def)
			require.NoError(t, err)
			b.CapabilityID = modelprofile.CapabilityStreaming
			_, err = BindDefinition(b, def)
			require.Error(t, err)
			_, err = SharedProbeContract(binding)
			require.Error(t, err)
			wire, err := BuildDefaultChatReasoningProbeRequest(binding)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, json.Unmarshal(wire, &body))
			require.Equal(t, false, body["stream"])
			require.EqualValues(t, 512, body[test.output])
			require.Equal(t, test.effort, body["reasoning_effort"])
			require.Equal(t, map[string]any{"type": test.toggle}, body["thinking"])
			require.Equal(t, test.split, body["reasoning_split"] == true)
			require.NotContains(t, body, "tools")
			response := fmt.Sprintf(`{"model":%q,"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"887","reasoning_content":"calculation"}}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`, binding.ExpectedUpstreamModel)
			usage, _, err := ObserveDefaultChatReasoning(binding, "application/json", strings.NewReader(response))
			require.NoError(t, err)
			require.Equal(t, 14, usage.TotalTokens)
			for _, mutated := range []string{
				strings.Replace(response, "calculation", "", 1), strings.Replace(response, "887", "886", 1),
				strings.Replace(response, `"stop"`, `"length"`, 1), strings.Replace(response, `"role":"assistant"`, `"role":"assistant","tool_calls":[{}]`, 1),
				strings.Replace(response, `"total_tokens":14`, `"total_tokens":15`, 1),
				strings.Replace(strings.Replace(response, `"completion_tokens":4`, `"completion_tokens":513`, 1), `"total_tokens":14`, `"total_tokens":523`, 1),
			} {
				_, _, err = ObserveDefaultChatReasoning(binding, "application/json", strings.NewReader(mutated))
				require.Error(t, err)
			}
		})
	}
}

package modelcapabilityqualification

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	publication "github.com/uniroute/unirouter/internal/modelcapabilitypublication"
	"github.com/uniroute/unirouter/internal/modelprofile"
)

func TestExistingFamilyDataProbeCompositions(t *testing.T) {
	for _, tc := range []struct{ id, version, protocol, probe string }{
		{"deepseek.v4-flash.api", "1.5.0", "protocol.deepseek-openai-chat.v5", DeepSeekStreamFunctionToolsProbeContractID},
		{"deepseek.v4-pro.api", "1.5.0", "protocol.deepseek-openai-chat.v5", DeepSeekStreamFunctionToolsProbeContractID},
		{"kimi.k2.6.api", "1.7.0", "protocol.kimi-openai-chat.v6", KimiStreamFunctionToolsProbeContractID},
		{"kimi.k2.7-code.api", "1.3.0", "protocol.kimi-openai-chat.v6", KimiStreamFunctionToolsProbeContractID},
		{"kimi.k3.api", "1.9.0", "protocol.kimi-openai-chat.k3.v6", KimiStreamFunctionToolsProbeContractID},
		{"minimax.m3.payg", "1.2.0", "protocol.minimax-m3-openai-chat.v10", MiniMaxM3StreamFunctionToolsProbeContractID},
		{"minimax.m3.payg", "1.2.0", "protocol.minimax-m3-openai-chat.v11", MiniMaxM3StreamFunctionToolsProbeContractID},
		{"minimax.m2.7-highspeed.payg", "1.2.0", "protocol.minimax-m2-openai-chat.v8", MiniMaxM27StreamFunctionToolsProbeContractID},
	} {
		t.Run(tc.id, func(t *testing.T) {
			p, ok := modelprofile.Lookup(tc.id, tc.version)
			require.True(t, ok)
			p.Version, p.ProtocolProfile = "99.0.0", tc.protocol
			if tc.id == "minimax.m3.payg" {
				p.ReasoningProfile = "reasoning.minimax-m3-adaptive-embedded.v2"
			}
			d, err := modelprofile.NewDefinition(p, p.Provider+"/"+strings.ToLower(p.UpstreamModelIDs[0]), "")
			require.NoError(t, err)
			b := Binding{OperationID: modelprofile.OperationOpenAIChat, CapabilityID: modelprofile.CapabilityFunctionTools,
				ExecutionProfileID: p.ID, ExecutionProfileVersion: p.Version, ProtocolProfileID: p.ProtocolProfile, ProtocolProfileVersion: "1.0.0",
				ProbeContractID: tc.probe, ProbeContractVersion: "1.0.0", ExpectedProvider: p.Provider, ExpectedUpstreamModel: p.UpstreamModelIDs[0], PublicPath: "/v1/chat/completions"}
			b, err = BindDefinition(b, d)
			require.NoError(t, err)
			body, err := BuildOpenAIChatFunctionToolsProbeRequest(b)
			require.NoError(t, err)
			groupKey, e := SharedProbeContract(b)
			require.NoError(t, e)
			require.Equal(t, b.ProbeContractID+"@"+b.ProbeContractVersion, groupKey)
			streaming := b
			streaming.CapabilityID = modelprofile.CapabilityStreaming
			otherKey, e := SharedProbeContract(streaming)
			require.NoError(t, e)
			require.Equal(t, groupKey, otherKey)
			otherBody, e := BuildOpenAIChatFunctionToolsProbeRequest(streaming)
			require.NoError(t, e)
			require.Equal(t, body, otherBody)
			if tc.id == "kimi.k3.api" {
				effort := b
				effort.ProbeContractVersion = KimiStreamReasoningEffortProbeVersion
				effort.CapabilityID = modelprofile.CapabilityReasoningEffort
				effort, e = BindDefinition(effort, d)
				require.NoError(t, e)
				key, e := SharedProbeContract(effort)
				require.NoError(t, e)
				require.NotEqual(t, groupKey, key)
			}
			var payload map[string]interface{}
			require.NoError(t, json.Unmarshal(body, &payload))
			require.Equal(t, true, payload["stream"])
			require.Equal(t, map[string]interface{}{"include_usage": true}, payload["stream_options"])
			protocol, _ := modelprofile.ResolveChatProtocolContract(p.ProtocolProfile)
			require.Equal(t, float64(1024), payload[protocol.OutputLimitField])
			if p.Provider == "deepseek" {
				require.NotContains(t, payload, "tool_choice")
			} else {
				require.Equal(t, "auto", payload["tool_choice"])
			}
			if tc.id == "minimax.m3.payg" {
				require.Equal(t, map[string]interface{}{"type": "adaptive"}, payload["thinking"])
			}
			bad := b
			bad.ExpectedProvider = "not-the-provider"
			_, err = BuildOpenAIChatFunctionToolsProbeRequest(bad)
			require.Error(t, err)
			if p.Provider == "minimax" {
				for _, cap := range []string{modelprofile.CapabilityPromptCache, modelprofile.CapabilityCacheReadUsage} {
					cache := b
					cache.CapabilityID = cap
					cache.ProbeContractID = MiniMaxPAYGM2ChatFunctionToolsProbeContractID
					cache.ProbeContractVersion = "2.0.0"
					if tc.id == "minimax.m3.payg" {
						cache.ProbeContractID = MiniMaxPAYGM3ChatFunctionToolsProbeContractID
					}
					cache, err = BindDefinition(cache, d)
					require.NoError(t, err)
					body, err = BuildOpenAIChatFunctionToolsProbeRequest(cache)
					require.NoError(t, err)
					require.Contains(t, string(body), `"stream":false`)
					require.Contains(t, string(body), "unirouter-cache-eligible-prefix")
				}
			}
		})
	}
}

func TestMiniMaxM31FlashProbeRequestsAndRequiresSplitReasoning(t *testing.T) {
	raw, err := os.ReadFile("../../capability-bundles/minimax-m31-bounded-inline-video.json")
	require.NoError(t, err)
	bundle, err := publication.DecodeBundleV2(raw)
	require.NoError(t, err)
	require.Len(t, bundle.Definitions, 1)
	definition, err := modelprofile.DecodeDefinition(bundle.Definitions[0])
	require.NoError(t, err)
	profile := definition.Profile()
	require.Equal(t, "MiniMax-M3.1-Flash", profile.UpstreamModelIDs[0])
	var binding Binding
	for _, row := range bundle.BindingDelta {
		if row.CapabilityID == modelprofile.CapabilityReasoning {
			binding, err = BindDefinition(Binding{
				CapabilityID: row.CapabilityID, OperationID: row.OperationID,
				ExecutionProfileID: row.ExecutionProfileID, ExecutionProfileVersion: row.ExecutionProfileVersion,
				ProtocolProfileID: row.ProtocolProfileID, ProtocolProfileVersion: row.ProtocolProfileVersion,
				ExpectedProvider: row.ExpectedProvider, ExpectedUpstreamModel: row.ExpectedUpstreamModel, PublicPath: row.PublicPath,
				ProbeContractID: row.ProbeContractID, ProbeContractVersion: row.ProbeContractVersion,
			}, definition)
			require.NoError(t, err)
			break
		}
	}
	require.Equal(t, MiniMaxM31StreamFunctionToolsProbeVersion, binding.ProbeContractVersion)
	request, err := BuildOpenAIChatFunctionToolsProbeRequest(binding)
	require.NoError(t, err)
	var input map[string]interface{}
	require.NoError(t, json.Unmarshal(request, &input))
	require.Equal(t, true, input["reasoning_split"])
	require.EqualValues(t, 1024, input["max_completion_tokens"])
	require.NotContains(t, input, "tool_choice")

	chunk := func(choices []map[string]interface{}, usage map[string]interface{}) string {
		msg := map[string]interface{}{
			"id": "fixture-only", "object": "chat.completion.chunk", "created": 1,
			"model": binding.ExpectedUpstreamModel, "choices": choices,
		}
		if usage != nil {
			msg["usage"] = usage
		}
		wire, err := json.Marshal(msg)
		require.NoError(t, err)
		return "data: " + string(wire) + "\n\n"
	}
	choice := func(delta map[string]interface{}, finish interface{}) []map[string]interface{} {
		return []map[string]interface{}{{"index": 0, "delta": delta, "finish_reason": finish}}
	}
	first := chunk(choice(map[string]interface{}{"role": "assistant"}, nil), nil)
	call := chunk(choice(map[string]interface{}{"tool_calls": []map[string]interface{}{
		{"index": 0, "id": "call_fixture", "type": "function", "function": map[string]string{
			"name": "unirouter_probe_echo", "arguments": `{"value":"UNIROUTER_TOOL_PROBE_OK"}`,
		}},
	}}, nil), nil)
	terminal := chunk(choice(map[string]interface{}{}, "tool_calls"), nil)
	usage := chunk([]map[string]interface{}{}, map[string]interface{}{"prompt_tokens": 467, "completion_tokens": 49, "total_tokens": 516})
	end := call + terminal + usage + "data: [DONE]\n\n"
	without, err := ValidateOpenAIChatStreamFunctionToolsForBinding(binding, "text/event-stream", strings.NewReader(first+end))
	require.Equal(t, "reasoning", OpenAIChatFunctionToolsErrorCode(err))
	require.True(t, without.ToolCallObserved)
	require.EqualValues(t, 516, without.TotalTokens)
	with, err := ValidateOpenAIChatStreamFunctionToolsForBinding(binding, "text/event-stream", strings.NewReader(
		first+chunk(choice(map[string]interface{}{"reasoning_content": "fixture split reasoning"}, nil), nil)+end))
	require.NoError(t, err)
	require.True(t, with.ToolCallObserved)
	require.True(t, with.ReasoningObserved)
	require.EqualValues(t, 516, with.TotalTokens)
}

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

func TestDeepSeekProDefaultEffortBundleAndProbe(t *testing.T) {
	bundle := func(name string) publication.BundleV2 {
		t.Helper()
		wire, err := os.ReadFile("../../capability-bundles/" + name + ".json")
		require.NoError(t, err)
		require.NoError(t, ValidateBundleSource(wire))
		b, err := publication.DecodeBundleV2(wire)
		require.NoError(t, err)
		return b
	}
	prior := bundle("deepseek-streamed-tools")
	definitions := map[string]modelprofile.Definition{}
	for _, raw := range prior.Definitions {
		d, err := modelprofile.DecodeDefinition(raw)
		require.NoError(t, err)
		definitions[d.Profile().UpstreamModelIDs[0]] = d
	}
	pro := definitions["deepseek-v4-pro"]
	require.Equal(t, "44ced8d4c67dc90c284f61db25930671c19bae4115809d9f1e5151b4f026e2c3", pro.Digest())
	require.Equal(t, modelprofile.CapabilityReasoningEffort, modelprofile.DefaultChatReasoningCapability(pro.Profile()))
	for _, previous := range prior.BindingDelta {
		if previous.ExpectedUpstreamModel == "deepseek-v4-pro" {
			require.NotEqual(t, modelprofile.CapabilityReasoningEffort, previous.CapabilityID)
		}
	}
	candidate := bundle("deepseek-pro-default-effort")
	require.Empty(t, candidate.Definitions)
	require.Len(t, candidate.BindingDelta, 1)
	require.Len(t, candidate.SelectorDelta, 1)
	row, selector := candidate.BindingDelta[0], candidate.SelectorDelta[0]
	require.Nil(t, selector.ExpectedPredecessor)
	require.Equal(t, DeepSeekProDefaultEffortProbeVersion, selector.Final.ProbeContractVersion)
	require.Equal(t, modelprofile.CapabilityReasoningEffort, row.CapabilityID)
	require.Equal(t, pro.Digest(), row.ProfileDefinitionDigest)
	bind := Binding{OperationID: row.OperationID, CapabilityID: row.CapabilityID, ExecutionProfileID: row.ExecutionProfileID,
		ExecutionProfileVersion: row.ExecutionProfileVersion, ProtocolProfileID: row.ProtocolProfileID, ProtocolProfileVersion: row.ProtocolProfileVersion,
		ProbeContractID: row.ProbeContractID, ProbeContractVersion: row.ProbeContractVersion, ExpectedProvider: row.ExpectedProvider,
		ExpectedUpstreamModel: row.ExpectedUpstreamModel, PublicPath: row.PublicPath}
	for _, version := range []string{DeepSeekStreamReasoningEffortProbeVersion, DeepSeekCurrentFlashDefaultEffortProbeVersion} {
		bad := bind
		bad.ProbeContractVersion = version
		_, err := BindDefinition(bad, pro)
		require.ErrorIs(t, err, ErrUnsupported)
	}
	wrongAxis := bind
	wrongAxis.CapabilityID = modelprofile.CapabilityReasoning
	_, err := BindDefinition(wrongAxis, pro)
	require.ErrorIs(t, err, ErrUnsupported)
	oldProfile, ok := modelprofile.Lookup(pro.Profile().ID, "1.5.0")
	require.True(t, ok)
	old, err := modelprofile.NewDefinition(oldProfile, pro.ProductLineageID(), "")
	require.NoError(t, err)
	oldBind := bind
	oldBind.ExecutionProfileVersion = oldProfile.Version
	_, err = BindDefinition(oldBind, old)
	require.ErrorIs(t, err, ErrUnsupported)
	flash := definitions["deepseek-v4-flash"]
	flashBind := bind
	flashBind.ExecutionProfileID, flashBind.ExpectedUpstreamModel = flash.Profile().ID, "deepseek-v4-flash"
	_, err = BindDefinition(flashBind, flash)
	require.ErrorIs(t, err, ErrUnsupported)
	flashBind.ProbeContractVersion = DeepSeekStreamReasoningEffortProbeVersion
	_, err = BindDefinition(flashBind, flash)
	require.NoError(t, err)
	_, err = BuildOpenAIChatFunctionToolsProbeRequest(bind)
	require.ErrorIs(t, err, ErrUnsupported)
	b, err := BindDefinition(bind, pro)
	require.NoError(t, err)
	_, err = SharedProbeContract(b)
	require.ErrorIs(t, err, ErrUnsupported, "this one axis is an independent Probe")
	wire, err := BuildOpenAIChatFunctionToolsProbeRequest(b)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(wire, &payload))
	require.Equal(t, "deepseek-v4-pro", payload["model"])
	require.EqualValues(t, 1024, payload["max_tokens"])
	require.Equal(t, "high", payload["reasoning_effort"])
	require.Equal(t, map[string]any{"type": "enabled"}, payload["thinking"])
	require.Equal(t, true, payload["stream"])
	require.NotContains(t, payload, "tool_choice")

	fixture, err := os.ReadFile("../adapters/testdata/deepseek_provider_completion_v6.sse")
	require.NoError(t, err)
	valid := strings.ReplaceAll(string(fixture), "deepseek-flash", "deepseek-v4-pro")
	boundary := strings.NewReplacer(`"completion_tokens":20`, `"completion_tokens":1024`, `"total_tokens":120`, `"total_tokens":1124`).Replace(valid)
	for _, body := range []string{valid, boundary} {
		observation, err := ValidateOpenAIChatStreamFunctionToolsForBinding(b, "text/event-stream", strings.NewReader(body))
		require.NoError(t, err)
		require.True(t, observation.ReasoningObserved && observation.ToolCallObserved)
		require.Equal(t, "tool_calls", observation.FinishReason)
		require.Equal(t, observation.PromptTokens+observation.CompletionTokens, observation.TotalTokens)
	}
	for name, bad := range map[string]string{
		"wrong model":  string(fixture),
		"wrong echo":   strings.Replace(valid, "UNIROUTER_TOOL_PROBE_OK", "other", 1),
		"no reasoning": strings.Replace(valid, `"reasoning_content":"brief",`, "", 1),
		"no terminal":  strings.Replace(valid, `"finish_reason":"tool_calls"`, `"finish_reason":null`, 1),
		"no done":      strings.Replace(valid, "data: [DONE]\n\n", "", 1),
		"no total":     strings.Replace(valid, `,"total_tokens":120`, "", 1),
		"null total":   strings.Replace(valid, `"total_tokens":120`, `"total_tokens":null`, 1),
		"wrong total":  strings.Replace(valid, `"total_tokens":120`, `"total_tokens":121`, 1),
		"alias total":  strings.Replace(valid, `"total_tokens":120`, `"TOTAL_TOKENS":120`, 1),
		"overrun":      strings.NewReplacer(`"completion_tokens":1024`, `"completion_tokens":1025`, `"total_tokens":1124`, `"total_tokens":1125`).Replace(boundary),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ValidateOpenAIChatStreamFunctionToolsForBinding(b, "text/event-stream", strings.NewReader(bad))
			require.Error(t, err)
		})
	}
}

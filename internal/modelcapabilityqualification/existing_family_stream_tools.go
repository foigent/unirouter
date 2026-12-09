package modelcapabilityqualification

import (
	"encoding/json"
	"slices"

	"github.com/uniroute/unirouter/internal/modelprofile"
)

const (
	DeepSeekProviderCompletionProbeContractID     = "unirouter.capability-probe.deepseek-chat-stream-tools.v2"
	DeepSeekMeaningfulStreamProbeVersion          = "2.0.0"
	DeepSeekStreamFunctionToolsProbeContractID    = "unirouter.capability-probe.deepseek-chat-stream-tools.v1"
	DeepSeekStreamReasoningEffortProbeVersion     = "2.0.0"
	DeepSeekCurrentFlashDefaultEffortProbeVersion = "3.0.0"
	DeepSeekProDefaultEffortProbeVersion          = "4.0.0"
	KimiStreamFunctionToolsProbeContractID        = "unirouter.capability-probe.kimi-chat-stream-tools.v1"
	KimiStreamReasoningEffortProbeVersion         = "2.0.0"
	KimiStreamReadWriteUsageProbeVersion          = "3.0.0"
	MiniMaxM31StreamFunctionToolsProbeVersion     = "2.0.0"
	MiniMaxM3StreamFunctionToolsProbeContractID   = "unirouter.capability-probe.minimax-m3-chat-stream-tools.v1"
)

const existingFamilyStreamProbeOutputLimit = 1024

func deepSeekProDefaultEffortProbe(b Binding) bool {
	return b.ProbeContractID == DeepSeekStreamFunctionToolsProbeContractID && b.ProbeContractVersion == DeepSeekProDefaultEffortProbeVersion
}

func existingFamilyStreamProbe(id string) bool {
	return id == DeepSeekProviderCompletionProbeContractID || id == DeepSeekStreamFunctionToolsProbeContractID || id == KimiStreamFunctionToolsProbeContractID || id == MiniMaxM3StreamFunctionToolsProbeContractID
}

func validExistingFamilyStreamComposition(b Binding, p modelprofile.Profile) bool {
	if !streamToolCapability(b.CapabilityID) && !(b.ProbeContractID == DeepSeekProviderCompletionProbeContractID && b.CapabilityID == modelprofile.CapabilityReasoningEffort) {
		return false
	}
	switch b.ProbeContractID {
	case DeepSeekProviderCompletionProbeContractID:
		compatibleProtocol := p.ProtocolProfile == modelprofile.DeepSeekProviderCompletionProtocol ||
			(p.ProtocolProfile == modelprofile.DeepSeekInlineJPEGProtocol && b.ProbeContractVersion == DeepSeekMeaningfulStreamProbeVersion)
		return p.Provider == "deepseek" && compatibleProtocol &&
			p.CacheUsageProfile == "cache-usage.deepseek-v4.v1" && p.ReasoningProfile == "reasoning.deepseek-v4-flash-thinking-toggle.v5" &&
			b.ExpectedUpstreamModel == "deepseek-flash" && len(p.UpstreamModelIDs) == 1 && p.UpstreamModelIDs[0] == "deepseek-flash" &&
			p.UpstreamModelFamily == "deepseek-flash" && p.UpstreamVersionPolicy == "floating"
	case DeepSeekStreamFunctionToolsProbeContractID:
		return p.Provider == "deepseek" && p.ProtocolProfile == "protocol.deepseek-openai-chat.v5" && p.CacheUsageProfile == "cache-usage.deepseek-v4.v1" &&
			slices.Contains([]string{"reasoning.deepseek-v4-flash-thinking-toggle.v5", "reasoning.deepseek-v4-pro-thinking-toggle.v5"}, p.ReasoningProfile)
	case KimiStreamFunctionToolsProbeContractID:
		if p.Provider != "kimi" || p.CacheUsageProfile != "cache-usage.kimi-platform.v1" {
			return false
		}
		return (p.ProtocolProfile == "protocol.kimi-openai-chat.k3.v6" && p.ReasoningProfile == "reasoning.kimi-k3-effort.v2") ||
			(p.ProtocolProfile == "protocol.kimi-openai-chat.v6" && slices.Contains([]string{"reasoning.kimi-k2.6-thinking-toggle.v2", "reasoning.kimi-k2.7-thinking-required.v2"}, p.ReasoningProfile))
	case MiniMaxM3StreamFunctionToolsProbeContractID:
		return compatibleMiniMaxM3StreamImplementation(p)
	}
	return false
}

func BuildExistingFamilyStreamFunctionToolsProbeRequest(b Binding) ([]byte, error) {
	if !existingFamilyStreamProbe(b.ProbeContractID) || b.validateDataDefinition() != nil {
		return nil, ErrUnsupported
	}
	p := b.definition.Profile()
	protocol, ok := modelprofile.ResolveChatProtocolContract(p.ProtocolProfile)
	if !ok || !protocol.StreamContract.FunctionToolDeltas || protocol.OutputLimitField == "" || protocol.OutputLimitMax < existingFamilyStreamProbeOutputLimit {
		return nil, ErrUnsupported
	}
	reasoning, ok := modelprofile.ResolveReasoningContract(p.ReasoningProfile)
	if !ok {
		return nil, ErrUnsupported
	}
	scenario, err := streamToolProbeScenarioForBinding(b)
	if err != nil {
		return nil, err
	}
	payload := map[string]interface{}{
		"model": b.ExpectedUpstreamModel, "stream": true, "stream_options": map[string]bool{"include_usage": true},
		"tool_choice": "auto", protocol.OutputLimitField: existingFamilyStreamProbeOutputLimit, "tools": scenario.tools(),
		"messages": []map[string]string{{"role": "user", "content": scenario.prompt}},
	}
	if b.ProbeContractID == DeepSeekProviderCompletionProbeContractID {
		payload[protocol.OutputLimitField] = 2048
	}
	// The M3.1 wire format places thinking in reasoning_content. Request
	// that documented format explicitly, matching the exact response validator.
	if b.ProbeContractID == MiniMaxM3StreamFunctionToolsProbeContractID &&
		b.ProbeContractVersion == MiniMaxM31StreamFunctionToolsProbeVersion && reasoning.SplitOutputRequired {
		payload[reasoning.SplitOutputField] = true
	}
	if control := reasoning.ToggleControl; control.Field != "" {
		if control.Field == "thinking" {
			// The existing Chat contract carries this control in thinking.type;
			// WireString describes that value, not a scalar thinking envelope.
			payload[control.Field] = map[string]string{"type": control.ProviderDefault}
		} else if control.WireType == modelprofile.ReasoningControlWireString {
			payload[control.Field] = control.ProviderDefault
		} else if slices.Contains(control.AllowedValues, "enabled") {
			payload[control.Field] = map[string]string{"type": "enabled"}
		} else {
			return nil, ErrUnsupported
		}
	}
	if deepSeekProDefaultEffortProbe(b) || b.ProbeContractID == DeepSeekProviderCompletionProbeContractID || (b.ProbeContractID == KimiStreamFunctionToolsProbeContractID && b.ProbeContractVersion == KimiStreamReasoningEffortProbeVersion) ||
		(b.ProbeContractID == DeepSeekStreamFunctionToolsProbeContractID && (b.ProbeContractVersion == DeepSeekStreamReasoningEffortProbeVersion || b.ProbeContractVersion == DeepSeekCurrentFlashDefaultEffortProbeVersion)) {
		// This version qualifies the existing provider-default effort together
		// with streamed tools. It does not prove differences between effort levels.
		payload[reasoning.EffortControl.Field] = reasoning.EffortControl.ProviderDefault
	}
	if slices.Contains(reasoning.UnsupportedRequestFieldsWhileActive, "tool_choice") {
		// Existing DeepSeek authority normalizes redundant auto to its exact
		// omitted provider default. The Probe uses that same admissible wire.
		if protocol.FunctionToolProviderDefaultChoice != "auto" {
			return nil, ErrUnsupported
		}
		delete(payload, "tool_choice")
	}
	return json.Marshal(payload)
}

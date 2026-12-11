package modelcapabilityqualification

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/uniroute/unirouter/internal/adapters"
	"github.com/uniroute/unirouter/internal/modelprofile"
)

const (
	DeepSeekFlashDefaultEffortProbeID      = "unirouter.capability-probe.deepseek-flash-default-effort.v1"
	DeepSeekFlashDefaultEffortProbeVersion = "1.0.0"
	defaultChatReasoningOutputLimit        = 512
)

const (
	defaultChatReasoningQuestion = "Calculate 37 times 28 minus 149. Give only the integer result."
	defaultChatReasoningAnswer   = "887"
)

func deepSeekFlashDefaultEffortComposition(b Binding, p modelprofile.Profile) bool {
	return b.OperationID == modelprofile.OperationOpenAIChat && b.CapabilityID == modelprofile.CapabilityReasoningEffort &&
		p.ID == "deepseek.v4.1-flash.api" && p.Version == "1.2.0" && p.Provider == "deepseek" && p.Region == "cn" &&
		b.ExpectedUpstreamModel == "deepseek-flash" && slices.Equal(p.UpstreamModelIDs, []string{b.ExpectedUpstreamModel}) &&
		slices.Equal(p.EndpointClasses, []string{modelprofile.EndpointClassDeepSeekOfficialOpenAI}) &&
		p.UpstreamModelFamily == "deepseek-flash" && p.UpstreamVersionPolicy == "floating" &&
		p.ProtocolProfile == modelprofile.DeepSeekInlineJPEGProtocol &&
		p.ReasoningProfile == "reasoning.deepseek-v4-flash-thinking-toggle.v5" &&
		p.CacheUsageProfile == "cache-usage.deepseek-v4.v1"
}

const (
	MiniMaxM31FlashDefaultReasoningProbeID      = "unirouter.capability-probe.minimax-m31-flash-default-reasoning.v1"
	MiniMaxM31FlashDefaultReasoningProbeVersion = "1.0.0"
)

func miniMaxM31FlashDefaultReasoningComposition(b Binding, p modelprofile.Profile) bool {
	return b.OperationID == modelprofile.OperationOpenAIChat && b.CapabilityID == modelprofile.CapabilityReasoning &&
		p.ID == "minimax.m3.1-flash.payg" && p.Version == "1.0.0" && p.Provider == "minimax" && p.Region == "cn" &&
		b.ExpectedUpstreamModel == "MiniMax-M3.1-Flash" && slices.Equal(p.UpstreamModelIDs, []string{b.ExpectedUpstreamModel}) &&
		slices.Equal(p.EndpointClasses, []string{modelprofile.EndpointClassMiniMaxOfficialCNOpenAIV1}) &&
		p.ProtocolProfile == "protocol.minimax-m31-openai-chat.v1" &&
		p.ReasoningProfile == "reasoning.minimax-m31-required-split.v1" &&
		p.CacheUsageProfile == "cache-usage.minimax-m31-openai.v1"
}

func defaultChatReasoningProfile(b Binding) (modelprofile.Profile, error) {
	p, err := b.ExecutionProfile()
	if err != nil {
		return p, ErrUnsupported
	}
	switch b.ProbeContractID {
	case DeepSeekFlashDefaultEffortProbeID:
		if b.ProbeContractVersion == DeepSeekFlashDefaultEffortProbeVersion && deepSeekFlashDefaultEffortComposition(b, p) {
			return p, nil
		}
	case MiniMaxM31FlashDefaultReasoningProbeID:
		if b.ProbeContractVersion == MiniMaxM31FlashDefaultReasoningProbeVersion && miniMaxM31FlashDefaultReasoningComposition(b, p) {
			return p, nil
		}
	}
	return p, ErrUnsupported
}

func BuildDefaultChatReasoningProbeRequest(b Binding) ([]byte, error) {
	p, err := defaultChatReasoningProfile(b)
	if err != nil {
		return nil, err
	}
	reasoning, ok := modelprofile.ResolveReasoningContract(p.ReasoningProfile)
	if !ok || reasoning.ToggleControl.Field != "thinking" ||
		!modelprofile.ReasoningControlProviderDefaultActive(reasoning.ToggleControl) ||
		reasoning.EffortControl.Field != "reasoning_effort" ||
		!modelprofile.ReasoningControlProviderDefaultActive(reasoning.EffortControl) {
		return nil, ErrUnsupported
	}
	payload, err := boundedChatProbePayload(p, b.ExpectedUpstreamModel, defaultChatReasoningQuestion, defaultChatReasoningOutputLimit)
	if err != nil {
		return nil, err
	}
	payload[reasoning.ToggleControl.Field] = map[string]string{"type": reasoning.ToggleControl.ProviderDefault}
	payload[reasoning.EffortControl.Field] = reasoning.EffortControl.ProviderDefault
	if reasoning.SplitOutputRequired {
		payload[reasoning.SplitOutputField] = true
	}
	return json.Marshal(payload)
}

func ObserveDefaultChatReasoning(b Binding, contentType string, reader io.Reader) (adapters.Usage, int, error) {
	p, err := defaultChatReasoningProfile(b)
	if err != nil {
		return adapters.Usage{}, 0, err
	}
	response, usage, size, err := readExactChatProbeResponse(contentType, b.ExpectedUpstreamModel, p.CacheUsageProfile,
		defaultChatReasoningOutputLimit, reader)
	if err != nil {
		return adapters.Usage{}, size, err
	}
	message := response.Choices[0].Message
	if strings.TrimSpace(message.Content) != defaultChatReasoningAnswer || strings.TrimSpace(message.Reasoning) == "" {
		return adapters.Usage{}, size, fmt.Errorf("Chat Probe lacks the expected answer and reasoning")
	}
	return usage, size, nil
}

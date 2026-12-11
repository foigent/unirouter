package modelcapabilityqualification

import (
	"fmt"
	"slices"

	"github.com/uniroute/unirouter/internal/modeloperation"
	"github.com/uniroute/unirouter/internal/modelprofile"
)

// These are typed Probe implementations, not model allowlists. Adding data
// cannot install an implementation or loosen its accepted protocol semantics.
// Legacy contracts keep their exact historical tuple validation.
var dataProbeImplementations = map[string]func(Binding, modelprofile.Profile) bool{
	ChatInlineWAVProbeID + "@" + ChatInlineWAVProbeVersion:                           chatInlineWAVComposition,
	ChatInlineTextFileProbeID + "@" + ChatInlineTextFileProbeVersion:                 chatInlineTextFileComposition,
	ChatInlineVideoProbeID + "@" + ChatInlineVideoProbeVersion:                       chatInlineVideoComposition,
	QwenStreamFunctionToolsProbeContractID + "@" + QwenHostedStreamToolsProbeVersion: validQwenStreamComposition,
	NativeToolProbeContractID + "@1.0.0": func(b Binding, p modelprofile.Profile) bool {
		return (modelprofile.NativeClientToolsProfile(p) || modelprofile.NativeInlineJPEGProfile(p)) &&
			b.CapabilityID != modelprofile.CapabilityVision && p.UpstreamModelIDs[0] == b.ExpectedUpstreamModel
	},
	NativeInlineJPEGProbeContractID + "@1.0.0": func(b Binding, p modelprofile.Profile) bool {
		return modelprofile.NativeInlineJPEGProfile(p) && b.CapabilityID == modelprofile.CapabilityVision && p.UpstreamModelIDs[0] == b.ExpectedUpstreamModel
	},
	ChatInlineJPEGProbeID + "@" + ChatInlineJPEGProbeVersion:                                   chatInlineJPEGComposition,
	ChatInlineJPEGProbeID + "@" + ChatInlineJPEGDeepSeek128Version:                             chatInlineJPEGComposition,
	ChatInlineJPEGProbeID + "@" + ChatInlineJPEGDeepSeekGridVersion:                            chatInlineJPEGComposition,
	MiniMaxM31FlashDefaultReasoningProbeID + "@" + MiniMaxM31FlashDefaultReasoningProbeVersion: miniMaxM31FlashDefaultReasoningComposition,
	DeepSeekFlashDefaultEffortProbeID + "@" + DeepSeekFlashDefaultEffortProbeVersion:           deepSeekFlashDefaultEffortComposition,
	PlainChatReasoningProbeID + "@" + PlainChatReasoningProbeVersion:                           plainChatReasoningComposition,
	DeepSeekProviderCompletionProbeContractID + "@1.0.0":                                       validExistingFamilyStreamComposition,
	DeepSeekProviderCompletionProbeContractID + "@" + DeepSeekMeaningfulStreamProbeVersion:     validExistingFamilyStreamComposition,
	QwenStreamFunctionToolsProbeContractID + "@" + QwenHybridStreamToolsProbeVersion:           validQwenStreamComposition,
	QwenStreamFunctionToolsProbeContractID + "@1.0.0":                                          validQwenStreamComposition,
	QwenProviderCompletionProbeContractID + "@1.0.0":                                           validQwenStreamComposition,
	MiniMaxM27StreamFunctionToolsProbeContractID + "@2.0.0": func(b Binding, p modelprofile.Profile) bool {
		return compatibleMiniMaxM2OptionalStreamCache(p) && streamToolCapability(b.CapabilityID)
	},
	MiniMaxPAYGM2ChatFunctionToolsProbeContractID + "@3.0.0": func(b Binding, p modelprofile.Profile) bool {
		return compatibleMiniMaxM2OptionalStreamCache(p) &&
			(b.CapabilityID == modelprofile.CapabilityCacheReadUsage || b.CapabilityID == modelprofile.CapabilityPromptCache)
	},
	DeepSeekStreamFunctionToolsProbeContractID + "@1.0.0": validExistingFamilyStreamComposition,
	DeepSeekStreamFunctionToolsProbeContractID + "@" + DeepSeekStreamReasoningEffortProbeVersion: func(b Binding, p modelprofile.Profile) bool {
		return b.CapabilityID == modelprofile.CapabilityReasoningEffort &&
			p.ID == "deepseek.v4-flash.api" && p.Version == "1.6.0" && p.Provider == "deepseek" &&
			p.ProtocolProfile == "protocol.deepseek-openai-chat.v5" &&
			p.ReasoningProfile == "reasoning.deepseek-v4-flash-thinking-toggle.v5" &&
			p.CacheUsageProfile == "cache-usage.deepseek-v4.v1"
	},
	DeepSeekStreamFunctionToolsProbeContractID + "@" + DeepSeekCurrentFlashDefaultEffortProbeVersion: func(b Binding, p modelprofile.Profile) bool {
		// Current Flash is a floating upstream identity. Component reuse does
		// not grant the new contract to the retired V4 Flash Definition.
		return b.CapabilityID == modelprofile.CapabilityReasoningEffort &&
			b.ExpectedUpstreamModel == "deepseek-flash" && p.Provider == "deepseek" &&
			len(p.UpstreamModelIDs) == 1 && p.UpstreamModelIDs[0] == "deepseek-flash" &&
			p.UpstreamModelFamily == "deepseek-flash" && p.UpstreamVersionPolicy == "floating" &&
			p.ProtocolProfile == "protocol.deepseek-openai-chat.v5" &&
			p.ReasoningProfile == "reasoning.deepseek-v4-flash-thinking-toggle.v5" &&
			p.CacheUsageProfile == "cache-usage.deepseek-v4.v1"
	},
	DeepSeekStreamFunctionToolsProbeContractID + "@" + DeepSeekProDefaultEffortProbeVersion: func(b Binding, p modelprofile.Profile) bool {
		return b.CapabilityID == modelprofile.CapabilityReasoningEffort &&
			p.ID == "deepseek.v4-pro.api" && p.Version == "1.6.0" && p.Provider == "deepseek" && p.Region == "cn" &&
			b.ExpectedUpstreamModel == "deepseek-v4-pro" && slices.Equal(p.UpstreamModelIDs, []string{b.ExpectedUpstreamModel}) &&
			slices.Equal(p.EndpointClasses, []string{modelprofile.EndpointClassDeepSeekOfficialOpenAI}) &&
			p.ProtocolProfile == "protocol.deepseek-openai-chat.v5" &&
			p.ReasoningProfile == "reasoning.deepseek-v4-pro-thinking-toggle.v5" &&
			p.CacheUsageProfile == "cache-usage.deepseek-v4.v1"
	},
	KimiStreamFunctionToolsProbeContractID + "@1.0.0": validExistingFamilyStreamComposition,
	KimiStreamFunctionToolsProbeContractID + "@" + KimiStreamReasoningEffortProbeVersion: func(b Binding, p modelprofile.Profile) bool {
		return b.CapabilityID == modelprofile.CapabilityReasoningEffort &&
			p.Provider == "kimi" && p.ProtocolProfile == "protocol.kimi-openai-chat.k3.v6" &&
			p.ReasoningProfile == "reasoning.kimi-k3-effort.v2" && p.CacheUsageProfile == "cache-usage.kimi-platform.v1"
	},
	KimiStreamFunctionToolsProbeContractID + "@" + KimiStreamReadWriteUsageProbeVersion: func(b Binding, p modelprofile.Profile) bool {
		return streamToolCapability(b.CapabilityID) && p.Provider == "kimi" && p.Region == "cn" &&
			slices.Equal(p.EndpointClasses, []string{modelprofile.EndpointClassKimiPlatformOpenAIV1}) &&
			len(p.UpstreamModelIDs) == 1 && p.UpstreamModelIDs[0] == b.ExpectedUpstreamModel &&
			slices.Contains([]string{"protocol.kimi-openai-chat.k3.v6", modelprofile.KimiK3InlineJPEGProtocol, modelprofile.KimiK3InlineVideoProtocol}, p.ProtocolProfile) && p.ReasoningProfile == "reasoning.kimi-k3-effort.v2" &&
			p.CacheUsageProfile == modelprofile.KimiChatReadWriteCacheUsageProfile
	},
	MiniMaxM3StreamFunctionToolsProbeContractID + "@1.0.0": validExistingFamilyStreamComposition,
	MiniMaxM3StreamFunctionToolsProbeContractID + "@" + MiniMaxM31StreamFunctionToolsProbeVersion: func(b Binding, p modelprofile.Profile) bool {
		return p.Provider == "minimax" && p.Region == "cn" && len(p.UpstreamModelIDs) == 1 &&
			slices.Equal(p.EndpointClasses, []string{modelprofile.EndpointClassMiniMaxOfficialCNOpenAIV1}) &&
			slices.Contains([]string{"protocol.minimax-m31-openai-chat.v1", modelprofile.MiniMaxM31InlineJPEGProtocol, modelprofile.MiniMaxM31InlineVideoProtocol}, p.ProtocolProfile) &&
			p.ReasoningProfile == "reasoning.minimax-m31-required-split.v1" &&
			p.CacheUsageProfile == "cache-usage.minimax-m31-openai.v1" && streamToolCapability(b.CapabilityID)
	},
	MiniMaxPAYGM3ChatFunctionToolsProbeContractID + "@2.0.0": func(b Binding, p modelprofile.Profile) bool {
		return compatibleMiniMaxM3StreamImplementation(p) &&
			(b.CapabilityID == modelprofile.CapabilityCacheReadUsage || b.CapabilityID == modelprofile.CapabilityPromptCache)
	},
	MiMoChatFunctionToolsProbeContractID + "@" + OpenAIChatRuntimeFunctionToolsProbeContractV2: func(b Binding, p modelprofile.Profile) bool {
		return p.Provider == "mimo" && p.Region == "cn" && len(p.UpstreamModelIDs) == 1 &&
			slices.Equal(p.EndpointClasses, []string{modelprofile.EndpointClassMiMoChinaPayGoOpenAIV1}) &&
			slices.Contains([]string{"protocol.mimo-openai-chat.v5", modelprofile.MiMo26InlineJPEGProtocol, modelprofile.MiMo26InlineAudioProtocol}, p.ProtocolProfile) && p.ReasoningProfile == "reasoning.mimo-v2.5-thinking-toggle.v1" &&
			p.CacheUsageProfile == "cache-usage.mimo-openai.v1" && b.CapabilityID != modelprofile.CapabilityStreaming &&
			streamToolCapability(b.CapabilityID)
	},
	GLMStreamFunctionToolsProbeContractID + "@1.0.0": func(b Binding, p modelprofile.Profile) bool {
		return p.Provider == "glm" && slices.Contains([]string{"protocol.glm-openai-chat.v7", "protocol.glm-openai-chat.glm5v.v6", modelprofile.GLM53InlineJPEGProtocol, modelprofile.GLM53InlineFileProtocol, modelprofile.GLM53PublicVideoProtocol}, p.ProtocolProfile) && streamToolCapability(b.CapabilityID)
	},
	MiniMaxM27StreamFunctionToolsProbeContractID + "@1.0.0": func(b Binding, p modelprofile.Profile) bool {
		return p.Provider == "minimax" && compatibleMiniMaxM2StreamImplementation(p) && streamToolCapability(b.CapabilityID)
	},
	MiniMaxPAYGM2ChatFunctionToolsProbeContractID + "@2.0.0": func(b Binding, p modelprofile.Profile) bool {
		// The streamed M2 implementation retains its existing nonstream cache
		// Probe. Neither a cache counter nor this binding claims a cache hit.
		return p.Provider == "minimax" && compatibleMiniMaxM2StreamImplementation(p) &&
			(b.CapabilityID == modelprofile.CapabilityCacheReadUsage || b.CapabilityID == modelprofile.CapabilityPromptCache)
	},
}

// This composition changes only explicit-stream cache-counter eligibility.
// Historical Probe implementations retain their original accepted tuples.
func compatibleMiniMaxM2OptionalStreamCache(p modelprofile.Profile) bool {
	return p.Provider == "minimax" && p.ProtocolProfile == "protocol.minimax-m2-openai-chat.v8" &&
		p.ReasoningProfile == "reasoning.minimax-m2-required-embedded.v2" &&
		p.CacheUsageProfile == "cache-usage.minimax-m27-openai.v3"
}

func compatibleMiniMaxM2StreamImplementation(p modelprofile.Profile) bool {
	// M2 v8 reuses tool assembly while retaining its existing nonstream child
	// index normalizer and required eligible cache counter. Content replay is
	// selected by the exact reasoning revision, never guessed from the model.
	return p.ProtocolProfile == "protocol.minimax-m27-openai-chat.v1" ||
		(p.ProtocolProfile == "protocol.minimax-m2-openai-chat.v8" &&
			slices.Contains([]string{"reasoning.minimax-m2-required-embedded.v1", "reasoning.minimax-m2-required-embedded.v2"}, p.ReasoningProfile) && p.CacheUsageProfile == "cache-usage.minimax-openai.v2")
}

func compatibleMiniMaxM3StreamImplementation(p modelprofile.Profile) bool {
	if p.Provider != "minimax" || p.CacheUsageProfile != "cache-usage.minimax-openai.v2" {
		return false
	}
	return (slices.Contains([]string{"protocol.minimax-m3-openai-chat.v10", "protocol.minimax-m3-openai-chat.v11"}, p.ProtocolProfile) && p.ReasoningProfile == "reasoning.minimax-m3-adaptive-embedded.v2") ||
		(p.ProtocolProfile == "protocol.minimax-m3-openai-chat.v11" && p.ReasoningProfile == "reasoning.minimax-m3-adaptive-embedded.v3")
}

func streamToolCapability(capability string) bool {
	return slices.Contains([]string{modelprofile.CapabilityStreaming, modelprofile.CapabilityReasoning,
		modelprofile.CapabilityTools, modelprofile.CapabilityFunctionTools, modelprofile.CapabilityToolChoiceAuto}, capability)
}

func ProbeImplementations() []modelprofile.ImplementationReference {
	refs := make([]modelprofile.ImplementationReference, 0, len(dataProbeImplementations))
	for id := range dataProbeImplementations {
		refs = append(refs, modelprofile.ImplementationReference{Kind: "capability_probe", ID: id})
	}
	modelprofile.SortImplementationReferences(refs)
	return refs
}

// BindDefinition validates an exact database/publication binding against an
// immutable data definition. It grants no observation, approval or execution.
func BindDefinition(b Binding, d modelprofile.Definition) (Binding, error) {
	b.definition = &d
	if err := b.validateDataDefinition(); err != nil {
		return Binding{}, err
	}
	return b, nil
}

func (b Binding) validateDataDefinition() error {
	if b.definition == nil || b.definition.Digest() == "" {
		return fmt.Errorf("%w: data definition absent", ErrUnsupported)
	}
	p := b.definition.Profile()
	identity, err := b.definition.OperationProtocolIdentity(b.OperationID)
	operation, knownOperation := modeloperation.LookupID(modeloperation.ID(b.OperationID))
	implementation := dataProbeImplementations[b.ProbeContractID+"@"+b.ProbeContractVersion]
	if err != nil || identity.ProtocolProfileID != b.ProtocolProfileID || identity.ProtocolProfileVersion != b.ProtocolProfileVersion ||
		p.ID != b.ExecutionProfileID || p.Version != b.ExecutionProfileVersion || p.Provider != b.ExpectedProvider ||
		!knownOperation || b.PublicPath != operation.Path || !slices.Contains(p.UpstreamModelIDs, b.ExpectedUpstreamModel) ||
		!slices.Contains(p.Capabilities, b.CapabilityID) || implementation == nil || !implementation(b, p) {
		return fmt.Errorf("%w: exact data Profile and typed Probe composition", ErrUnsupported)
	}
	return nil
}

func (b Binding) ExecutionProfile() (modelprofile.Profile, error) {
	if b.definition != nil {
		if err := b.validateDataDefinition(); err != nil {
			return modelprofile.Profile{}, err
		}
		return b.definition.Profile(), nil
	}
	p, ok := modelprofile.Lookup(b.ExecutionProfileID, b.ExecutionProfileVersion)
	if !ok {
		return modelprofile.Profile{}, fmt.Errorf("%w: compiled Profile unavailable", ErrUnsupported)
	}
	return p, nil
}

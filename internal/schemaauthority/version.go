// Package schemaauthority owns the exact schema identity supported by the
// current binary's lifecycle gates. It deliberately contains no migration
// runner or product-domain policy.
package schemaauthority

const LegacyCapabilityHead = "000113_glm_stream_function_tools_qualification"
const CapabilityExpandHead = "000114_capability_delivery_expand"
const StreamCounterExpandHead = "000115_stream_counter_version"
const SourceFactsExpandHead = "000116_execution_source_facts"
const ObservationExpandHead = "000117_execution_observations"
const BudgetSnapshotExpandHead = "000118_source_budget_snapshots"
const ContentCaptureExpandHead = "000119_execution_content_capture"
const ContentReclaimExpandHead = "000120_unpublished_content_reclamation"
const PreDispatchExpandHead = "000121_gateway_pre_dispatch_terminal"
const ScopedContentExpandHead = "000122_scoped_content_policy"
const XInsightPolicyExpandHead = "000123_xinsight_policy_delegation"
const XInsightAdoptionExpandHead = "000124_xinsight_receiver_adoption"
const XInsightCredentialExpandHead = "000125_xinsight_control_credential_lifecycle"
const CommercialLicenseRetirementHead = "000126_commercial_license_retirement"
const XInsightCommunicationHead = "000127_xinsight_communication_policy"
const UpstreamReleaseObservationHead = "000128_upstream_release_observation"
const UpstreamObservationRestoreHead = "000129_upstream_observation_restore_namespace"
const UpgradeAdmissionRecoveryHead = "000130_upgrade_admission_recovery"
const CustomerStandardPricingHead = "000131_customer_standard_pricing"
const OpenAIResponsesToolsHead = "000132_openai_responses_client_tools"
const MediaChargeSourceHead = "000133_media_charge_source_facts"
const NativeInlineJPEGHead = "000134_native_inline_jpeg_public_bindings"
const CanonicalMediaJobHead = "000135_canonical_media_job_authority"
const AsyncMediaProviderTaskHead = "000136_async_media_provider_task"
const MediaCustomerSettlementHead = "000137_media_customer_settlement"
const MediaSpeechTokenSettlementHead = "000138_media_speech_token_settlement"
const LatestSupportedMigration = MediaSpeechTokenSettlementHead

func SupportedSchemaHeads() []string {
	return []string{LegacyCapabilityHead, CapabilityExpandHead, StreamCounterExpandHead, SourceFactsExpandHead, ObservationExpandHead, BudgetSnapshotExpandHead, ContentCaptureExpandHead, ContentReclaimExpandHead, PreDispatchExpandHead, ScopedContentExpandHead, XInsightPolicyExpandHead, XInsightAdoptionExpandHead, XInsightCredentialExpandHead, CommercialLicenseRetirementHead, XInsightCommunicationHead, UpstreamReleaseObservationHead, UpstreamObservationRestoreHead, UpgradeAdmissionRecoveryHead, CustomerStandardPricingHead, OpenAIResponsesToolsHead, MediaChargeSourceHead, NativeInlineJPEGHead, CanonicalMediaJobHead, AsyncMediaProviderTaskHead, MediaCustomerSettlementHead, MediaSpeechTokenSettlementHead}
}

func HasUpgradeAdmissionRecovery(head string) bool {
	return head == UpgradeAdmissionRecoveryHead || head == CustomerStandardPricingHead || head == OpenAIResponsesToolsHead || head == MediaChargeSourceHead || head == NativeInlineJPEGHead || head == CanonicalMediaJobHead || head == AsyncMediaProviderTaskHead || head == MediaCustomerSettlementHead || head == MediaSpeechTokenSettlementHead
}

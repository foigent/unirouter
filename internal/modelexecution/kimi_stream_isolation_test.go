package modelexecution

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uniroute/unirouter/internal/executionevidence"
	"github.com/uniroute/unirouter/internal/modeloperation"
	"github.com/uniroute/unirouter/internal/modelprofile"
	"github.com/uniroute/unirouter/internal/modelrouting"
	"github.com/uniroute/unirouter/internal/releaseexecution"
)

func TestOfflineKimiK3StreamIsolationScope(t *testing.T) {
	load := func(file string) modelprofile.Definition {
		t.Helper()
		wire, err := os.ReadFile("../../capability-bundles/" + file)
		require.NoError(t, err)
		var bundle struct {
			Definitions []json.RawMessage `json:"definitions"`
		}
		require.NoError(t, json.Unmarshal(wire, &bundle))
		for _, raw := range bundle.Definitions {
			def, err := modelprofile.DecodeDefinition(raw)
			require.NoError(t, err)
			if def.ProductLineageID() == "kimi/kimi-k3" {
				return def
			}
		}
		t.Fatalf("fixture has no Kimi K3 definition: %s", file)
		return modelprofile.Definition{}
	}
	makeRequest := func(def modelprofile.Definition) preparedRequest {
		plan, route := unitCanonicalPlan(t)
		plan.Definition = def
		plan.RequiredCapabilities = []string{"reasoning", "streaming"}
		plan.CapabilityRequirements = []modelrouting.CapabilityRequirement{
			{CapabilityID: "reasoning", Origins: []string{modelrouting.CapabilityOriginProviderDefault}},
			{CapabilityID: "streaming", Origins: []string{modelrouting.CapabilityOriginExplicitRequest}},
		}
		plan.ReleaseExecution = &releaseexecution.Snapshot{ProfileDefinitionDigest: def.Digest(), CapabilityPins: []releaseexecution.CapabilityPin{
			{DeploymentID: 2, OperationID: plan.ModelOperationID, CapabilityID: "reasoning", ApprovalID: 5, DecisionContract: releaseexecution.DecisionContract},
			{DeploymentID: 2, OperationID: plan.ModelOperationID, CapabilityID: "streaming", ApprovalID: 6, DecisionContract: releaseexecution.DecisionContract},
		}}
		route.Provider, route.UpstreamModel, route.BaseURL = "kimi", "kimi-k3", "https://api.moonshot.cn/v1"
		route.Evidence.CapabilityEvidence = []executionevidence.CapabilityEntry{
			{CapabilityID: "reasoning", SupportState: "enabled", EvidenceState: "production_approved", EvidenceRef: "capability_approval:5", Revision: 5},
			{CapabilityID: "streaming", SupportState: "enabled", EvidenceState: "production_approved", EvidenceRef: "capability_approval:6", Revision: 6},
		}
		return preparedRequest{plan: plan, route: route, evidence: route.Evidence, identity: AttemptIdentity{Endpoint: modeloperation.PathChatCompletions}}
	}
	for _, file := range []string{"kimi-qwen27b-bounded-inline-video.json", "kimi-k3-cache-read-write.json"} {
		t.Run(file, func(t *testing.T) {
			def := load(file)
			require.True(t, makeRequest(def).usesLockedKimiK3StreamDispatch(), def.Digest())
			for _, tc := range []struct {
				name   string
				mutate func(*preparedRequest)
			}{
				{"public V2", func(r *preparedRequest) { r.publicEvidence = &executionevidence.EvidenceV2{} }},
				{"different origin", func(r *preparedRequest) { r.route.BaseURL += "/" }},
				{"different provider", func(r *preparedRequest) { r.route.Provider = "alternate" }},
				{"probe", func(r *preparedRequest) { r.route.RequiresProbe = true }},
				{"verify", func(r *preparedRequest) { r.evidence.AuthorityMode = executionevidence.ModeVerify }},
				{"legacy contract", func(r *preparedRequest) {
					r.evidence.ExecutionContractSource = executionevidence.ContractSourceLegacyAdapter
				}},
				{"canary", func(r *preparedRequest) { r.plan.RuntimeStage = "canary" }},
				{"no sealed execution", func(r *preparedRequest) { r.plan.ReleaseExecution = nil }},
				{"nonstream", func(r *preparedRequest) { r.plan.RequiredCapabilities = []string{"reasoning"} }},
				{"explicit reasoning", func(r *preparedRequest) {
					r.plan.CapabilityRequirements[0].Origins = []string{modelrouting.CapabilityOriginExplicitRequest}
				}},
				{"tools", func(r *preparedRequest) { r.plan.RequiredCapabilities = append(r.plan.RequiredCapabilities, "tools") }},
				{"wrong qualified cap", func(r *preparedRequest) { r.evidence.CapabilityEvidence[1].CapabilityID = "vision" }},
				{"wrong pin", func(r *preparedRequest) { r.plan.ReleaseExecution.CapabilityPins[1].ApprovalID++ }},
				{"wrong pin deployment", func(r *preparedRequest) { r.plan.ReleaseExecution.CapabilityPins[1].DeploymentID++ }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					r := makeRequest(def)
					tc.mutate(&r)
					require.False(t, r.usesLockedKimiK3StreamDispatch())
				})
			}
		})
	}
}

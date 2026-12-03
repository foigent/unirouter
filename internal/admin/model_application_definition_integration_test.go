//go:build integration

package admin

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uniroute/unirouter/internal/auth"
	"github.com/uniroute/unirouter/internal/gateway"
	"github.com/uniroute/unirouter/internal/modeloperation"
	"github.com/uniroute/unirouter/internal/modelprofile"
	"github.com/uniroute/unirouter/internal/releaseexecution"
	"github.com/uniroute/unirouter/internal/routingpolicy"
	"github.com/uniroute/unirouter/internal/runtimechange"
	"github.com/uniroute/unirouter/internal/testutil"
)

func TestDataCandidateUsesSameStableProductAndConnectionWithoutMutatingLegacyIntegration(t *testing.T) {
	testDataDefinitionOnboarding(t, false)
}

func TestUncompiledDataFirstModelCreationThroughQualificationAndReleaseIntegration(t *testing.T) {
	testDataDefinitionOnboarding(t, true)
}

func TestPublishedGLM53NonzeroProjectQuoteIntegration(t *testing.T) {
	t.Setenv("TEST_UR_NONZERO_PROJECT_QUOTE", "1")
	testDataDefinitionOnboarding(t, true)
}

func testDataDefinitionOnboarding(t *testing.T, dataFirst bool) {
	pool := testutil.SetupMigratedTestDB(t)
	ctx := t.Context()
	var org, actor int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO orgs(name,status,org_type) VALUES('data-candidate','active','customer') RETURNING id`).Scan(&org))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO users(org_id,username,password_hash,organization_role,role,status) VALUES($1,'data-candidate','fixture','org_admin','org_admin','active') RETURNING id`, org).Scan(&actor))
	h := NewHandlerWithAPIKeyHashSecret(pool, "data-fixture", "data-http-hash-secret", []byte("0123456789abcdef01234567"), nil)
	actorRequest := canonicalApplicationAuthorizedRequest(org, actor)
	request := canonicalModelApplicationCreateRequest{
		Connection:  canonicalConnectionInput{Name: "Data candidate GLM", Provider: "glm", BaseURL: "https://open.bigmodel.cn/api/paas/v4", AdapterType: "openai_compatible", AdapterConfig: json.RawMessage(`{"endpoint_path_mode":"base_relative"}`)},
		PublicModel: canonicalPublicModelInput{ModelName: "data-glm-stable", ExecutionProfileID: "glm.5.3.api", ExecutionProfileVersion: "1.9.0"},
		Deployment:  canonicalDeploymentInput{UpstreamModel: "glm-5.3"}, Credential: canonicalCredentialInput{APIKey: "isolated-test-secret"},
		Operation: canonicalOperationInput{OperationID: string(modeloperation.IDChatCompletions)},
	}
	legacy := createCanonicalApplicationForTest(t, h, actorRequest, request, http.StatusCreated)
	p, ok := modelprofile.Lookup("glm.5.3.api", "1.9.0")
	require.True(t, ok)
	p.Version = "99.0.0"
	if dataFirst {
		p.ID = "fixture.uncompiled.first-chat"
	}
	_, compiled := modelprofile.Lookup(p.ID, p.Version)
	require.False(t, compiled)
	d, err := modelprofile.NewDefinition(p, "glm/glm-5.3", "")
	require.NoError(t, err)
	// Isolated immutable storage fixture, never a Target publication receipt.
	// The materializer's real import/apply/ambiguity path has separate DB tests.
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	wire := []byte(`{"fixture":"candidate creation"}`)
	_, err = tx.Exec(ctx, `INSERT INTO capability_publications(publication_id,kind,legacy_through,legacy_projection_digest,expected_projection_digest,result_projection_digest,plan_digest,plan_bytes,materializer_contract,target_identity,publisher_identity)
VALUES('candidate-fixture','legacy_import','000113_glm_stream_function_tools_qualification',$1,$1,$1,$2,$3,'fixture','{}','{}')`, strings.Repeat("0", 64), fmt.Sprintf("%x", sha256.Sum256(wire)), wire)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('unirouter.capability_publication_id','candidate-fixture',true)`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO model_profile_definitions(definition_digest,profile_id,profile_version,product_lineage_id,schema_version,canonical_bytes,publication_id) VALUES($1,$2,$3,$4,$5,$6,'candidate-fixture')`, d.Digest(), p.ID, p.Version, d.ProductLineageID(), modelprofile.DefinitionSchemaV1, d.CanonicalBytes())
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO model_capability_probe_contract_bindings(operation_id,capability_id,execution_profile_id,execution_profile_version,protocol_profile_id,protocol_profile_version,probe_contract_id,probe_contract_version,expected_provider,expected_upstream_model,public_path,introduced_publication_id,profile_definition_digest)
SELECT operation_id,capability_id,$3,$1,protocol_profile_id,protocol_profile_version,probe_contract_id,probe_contract_version,expected_provider,expected_upstream_model,public_path,'candidate-fixture',$2
FROM model_capability_probe_contract_bindings WHERE execution_profile_id='glm.5.3.api' AND execution_profile_version='1.9.0'`, p.Version, d.Digest(), p.ID)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO model_capability_current_probe_contracts(operation_id,capability_id,execution_profile_id,execution_profile_version,protocol_profile_id,protocol_profile_version,probe_contract_id,probe_contract_version)
SELECT operation_id,capability_id,$2,$1,protocol_profile_id,protocol_profile_version,probe_contract_id,probe_contract_version FROM model_capability_current_probe_contracts WHERE execution_profile_id='glm.5.3.api' AND execution_profile_version='1.9.0'`, p.Version, p.ID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))
	request.Connection = canonicalConnectionInput{ID: legacy.Application.Connection.ID}
	request.PublicModel = canonicalPublicModelInput{ID: legacy.Application.PublicModel.ID}
	request.Credential = canonicalCredentialInput{BindingID: legacy.Application.Credential.Bindings[0].ID}
	request.Deployment.ProfileDefinitionDigest = d.Digest()
	request.Deployment.MaxContext = canonicalTestPtr(128000)
	request.Deployment.DefaultMaxOutput = canonicalTestPtr(4096)
	if dataFirst {
		request.PublicModel = canonicalPublicModelInput{ModelName: "first-uncompiled-model"}
		request.Deployment.MaxContext, request.Deployment.DefaultMaxOutput = nil, nil
	}
	candidate := createCanonicalApplicationForTest(t, h, actorRequest, request, http.StatusCreated)
	require.NotEqual(t, legacy.Application.Deployment.ID, candidate.Application.Deployment.ID)
	require.Equal(t, legacy.Application.Connection.ID, candidate.Application.Connection.ID)
	if dataFirst {
		require.NotEqual(t, legacy.Application.PublicModel.ID, candidate.Application.PublicModel.ID)
		require.Equal(t, p.ID, candidate.Application.PublicModel.ExecutionProfileID)
		require.Equal(t, p.Version, candidate.Application.PublicModel.ExecutionProfileVersion)
	} else {
		require.Equal(t, legacy.Application.PublicModel.ID, candidate.Application.PublicModel.ID)
		require.Equal(t, "1.9.0", candidate.Application.PublicModel.ExecutionProfileVersion)
	}
	require.Equal(t, d.Digest(), candidate.Application.Operations[0].ProfileDefinitionDigest)
	require.Equal(t, "99.0.0", candidate.Application.Operations[0].ExecutionProfileVersion)
	require.Len(t, candidate.Application.Operations[0].CapabilityProbeContracts, 5)
	require.True(t, candidate.Application.Operations[0].ProbeAvailable)
	replayed := createCanonicalApplicationForTest(t, h, actorRequest, request, http.StatusCreated)
	require.Equal(t, candidate.Application.Deployment.ID, replayed.Application.Deployment.ID)
	require.True(t, replayed.Reused.Deployment)
	catalogRequest := actorRequest(http.MethodGet, fmt.Sprintf("/api/v1/model-execution-profiles?public_model_id=%d", candidate.Application.PublicModel.ID), "")
	catalog := httptest.NewRecorder()
	h.ListModelExecutionProfiles(catalog, catalogRequest)
	require.Equal(t, http.StatusOK, catalog.Code, catalog.Body.String())
	require.Contains(t, catalog.Body.String(), d.Digest())
	require.Contains(t, catalog.Body.String(), "99.0.0")
	var described struct {
		Data []profileDefinitionCatalogEntry `json:"data"`
	}
	require.NoError(t, json.Unmarshal(catalog.Body.Bytes(), &described))
	foundDescription := false
	for _, item := range described.Data {
		if item.DefinitionDigest == d.Digest() {
			foundDescription = true
			require.Equal(t, modelprofile.DescribeParameterControls(p), item.ParameterControls)
		}
	}
	require.True(t, foundDescription, "the unpublished-in-binary revision has its own exact controls")
	if dataFirst {
		// Replaying omitted defaults cannot admit a changed explicit zero. No
		// mutation/receipt may be added on any rejected first-model command.
		send := func(input canonicalModelApplicationCreateRequest, key string, status int) canonicalModelApplicationCreateResult {
			wire, err := json.Marshal(input)
			require.NoError(t, err)
			w := httptest.NewRecorder()
			serveCanonicalApplicationCreateForTest(t, h, w, actorRequest(http.MethodPost, "/api/v1/model-deployments", string(wire)), key)
			require.Equal(t, status, w.Code, w.Body.String())
			var result canonicalModelApplicationCreateResult
			if status == http.StatusCreated || status == http.StatusOK {
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			}
			return result
		}
		send(request, "first-data-defaults", http.StatusCreated)
		require.True(t, send(request, "first-data-defaults", http.StatusOK).IdempotencyReplay)
		for _, field := range []string{"context", "output", "deployment_context", "deployment_output"} {
			bad := request
			switch field {
			case "context":
				bad.PublicModel.ContextLength = canonicalTestPtr(0)
			case "output":
				bad.PublicModel.OutputLimit = canonicalTestPtr(0)
			case "deployment_context":
				bad.Deployment.MaxContext = canonicalTestPtr(0)
			case "deployment_output":
				bad.Deployment.DefaultMaxOutput = canonicalTestPtr(0)
			}
			send(bad, "first-data-defaults", http.StatusConflict)
			send(bad, "first-data-invalid-"+field, http.StatusBadRequest)
		}
		bad := request
		bad.PublicModel.ExecutionProfileID, bad.PublicModel.ExecutionProfileVersion = p.ID, "98.0.0"
		send(bad, "first-data-address", http.StatusConflict)
		bad = request
		bad.Deployment.ProfileDefinitionDigest = strings.Repeat("f", 64)
		send(bad, "first-data-unpublished", http.StatusBadRequest)
		var count int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM model_registry WHERE org_id=$1 AND model_name='first-uncompiled-model'`, org).Scan(&count))
		require.Equal(t, 1, count)
		for query, expected := range map[string]string{
			"source=published&page=1&page_size=1":                  d.Digest(),
			"source=published&page=2&page_size=1":                  `"data":[]`,
			"source=published&provider=glm&upstream_model=glm-5.3": d.Digest(),
			"source=published&provider=not-glm":                    `"data":[]`,
		} {
			w := httptest.NewRecorder()
			h.ListModelExecutionProfiles(w, actorRequest(http.MethodGet, "/api/v1/model-execution-profiles?"+query, ""))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), expected)
		}
	} else {
		// DF-02: a later same compiled address with lineage B must not replace
		// the established compiled bootstrap of a model attached to lineage A.
		compiledProfile, ok := modelprofile.Lookup("glm.5.3.api", "1.9.0")
		require.True(t, ok)
		b, err := modelprofile.NewDefinition(compiledProfile, "fixture/unrelated-lineage", "")
		require.NoError(t, err)
		tx, err := pool.Begin(ctx)
		require.NoError(t, err)
		defer tx.Rollback(ctx)
		wire := []byte(`{"fixture":"later same-address publication"}`)
		_, err = tx.Exec(ctx, `INSERT INTO capability_publications(publication_id,predecessor_id,kind,expected_projection_digest,result_projection_digest,plan_digest,plan_bytes,bundle_digest,bundle_bytes,materializer_contract,target_identity,publisher_identity)
VALUES('later-fixture','candidate-fixture','delta',$1,$1,$2,$3,$2,$3,'fixture','{}','{}')`, strings.Repeat("0", 64), fmt.Sprintf("%x", sha256.Sum256(wire)), wire)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, `SELECT set_config('unirouter.capability_publication_id','later-fixture',true)`)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, `INSERT INTO model_profile_definitions(definition_digest,profile_id,profile_version,product_lineage_id,schema_version,canonical_bytes,publication_id) VALUES($1,$2,$3,$4,$5,$6,'later-fixture')`, b.Digest(), compiledProfile.ID, compiledProfile.Version, b.ProductLineageID(), modelprofile.DefinitionSchemaV1, b.CanonicalBytes())
		require.NoError(t, err)
		require.NoError(t, tx.Commit(ctx))
		createCanonicalApplicationForTest(t, h, actorRequest, request, http.StatusCreated)
		w := httptest.NewRecorder()
		h.ListModelExecutionProfiles(w, catalogRequest.Clone(catalogRequest.Context()))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), d.Digest())
		require.NotContains(t, w.Body.String(), b.Digest())
	}
	// A revision for a different stable product cannot create a candidate or
	// assign lineage as a side effect of a rejected application.
	otherRequest := request
	otherRequest.PublicModel = canonicalPublicModelInput{ModelName: "other-data-glm", ExecutionProfileID: "glm.5.2.api", ExecutionProfileVersion: "1.9.0"}
	otherRequest.Deployment = canonicalDeploymentInput{UpstreamModel: "glm-5.2"}
	other := createCanonicalApplicationForTest(t, h, actorRequest, otherRequest, http.StatusCreated)
	var beforeCount, afterCount int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM model_deployments WHERE customer_org_id=$1`, org).Scan(&beforeCount))
	bad := request
	bad.PublicModel = canonicalPublicModelInput{ID: other.Application.PublicModel.ID}
	createCanonicalApplicationForTest(t, h, actorRequest, bad, http.StatusBadRequest)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM model_deployments WHERE customer_org_id=$1`, org).Scan(&afterCount))
	require.Equal(t, beforeCount, afterCount)
	var otherLineage string
	require.NoError(t, pool.QueryRow(ctx, `SELECT COALESCE(product_lineage_id,'') FROM model_registry WHERE id=$1`, other.Application.PublicModel.ID).Scan(&otherLineage))
	require.Empty(t, otherLineage)
	// The real administrative Probe owner uses the stored definition. The
	// injected transport proves request and evidence, with no Provider network.
	calls := 0
	h.SetModelDeploymentProbeHTTPDoer(canonicalOperationProbeDoerFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "/api/paas/v4/chat/completions", r.URL.Path)
		require.Equal(t, "glm-5.3", body["model"])
		require.Equal(t, float64(64), body["max_tokens"])
		require.Equal(t, false, body["stream"])
		return canonicalProbeHTTPResponse(200, `{"model":"glm-5.3","choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`), nil
	}))
	probe := serveCanonicalOperationProbeForTest(t, h, actorRequest, candidate.Application.Deployment.ID, string(modeloperation.IDChatCompletions), legacy.Application.Credential.Bindings[0].ID, "", http.StatusOK)
	require.True(t, probe.Success)
	require.Equal(t, 1, calls)
	var summaryDigest, oldDigest, oldState string
	var oldRevision int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT request_summary->>'profile_definition_digest' FROM model_deployment_probes WHERE probe_id=$1`, probe.ProbeID).Scan(&summaryDigest))
	require.Equal(t, d.Digest(), summaryDigest)
	require.NoError(t, pool.QueryRow(ctx, `SELECT COALESCE(profile_definition_digest,''),evidence_state,revision FROM model_deployment_operations WHERE deployment_id=$1 AND operation_id=$2`, legacy.Application.Deployment.ID, modeloperation.IDChatCompletions).Scan(&oldDigest, &oldState, &oldRevision))
	require.Empty(t, oldDigest)
	require.Equal(t, legacy.Application.Operations[0].EvidenceState, oldState)
	require.Equal(t, legacy.Application.Operations[0].Revision, oldRevision)

	stream, err := os.ReadFile("../adapters/testdata/glm_stream_tools.sse")
	require.NoError(t, err)
	validResponse := false
	h.SetModelDeploymentProbeHTTPDoer(canonicalOperationProbeDoerFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, true, body["stream"])
		require.Equal(t, "auto", body["tool_choice"])
		require.Equal(t, float64(1024), body["max_tokens"])
		require.Equal(t, "glm-5.3", body["model"])
		response := string(stream)
		if !validResponse {
			response = strings.Replace(response, `"usage":`, `"unexpected":true,"usage":`, 1)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(response))}, nil
	}))
	capabilityPath := fmt.Sprintf("/api/v1/model-deployments/%d/operations/openai.chat_completions.v1/capabilities/function_tools", candidate.Application.Deployment.ID)
	setPath := func(r *http.Request) {
		r.SetPathValue("deploymentID", strconv.FormatInt(candidate.Application.Deployment.ID, 10))
		r.SetPathValue("operationID", string(modeloperation.IDChatCompletions))
		r.SetPathValue("capabilityID", "function_tools")
	}
	read := func() modelCapabilityQualificationView {
		r := actorRequest(http.MethodGet, capabilityPath, "")
		setPath(r)
		w := httptest.NewRecorder()
		h.GetCanonicalModelCapabilityQualification(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var view modelCapabilityQualificationView
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
		require.Equal(t, d.Digest(), view.ProfileDefinitionDigest)
		require.Equal(t, "99.0.0", view.ExecutionProfileVersion)
		return view
	}
	var successfulProbe modelCapabilityProbeResult
	for _, valid := range []bool{false, true} {
		validResponse = valid
		r := actorRequest(http.MethodPost, capabilityPath+"/probes", fmt.Sprintf(`{"credential_binding_id":%d}`, legacy.Application.Credential.Bindings[0].ID))
		setPath(r)
		w := httptest.NewRecorder()
		h.ProbeCanonicalModelCapability(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var result modelCapabilityProbeResult
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.True(t, result.ProviderSuccess, "%+v", result)
		require.True(t, result.Current, "%+v", result)
		require.Equal(t, valid, result.Success)
		view := read()
		require.NotNil(t, view.LatestProbe, "stored data revision evidence must be visible without changing the stable model Profile")
		require.Equal(t, result.CapabilityProbeID, view.LatestProbe.CapabilityProbeID)
		require.Equal(t, valid, view.LatestProbe.Success)
		require.True(t, view.LatestProbe.Current)
		if valid {
			require.Equal(t, "probed_awaiting_approval", view.State)
			successfulProbe = result
		} else {
			require.Equal(t, "probe_failed", view.State)
		}
	}
	var operatorOrg, approver int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO orgs(name,status,org_type) VALUES('data-approval','active','platform') RETURNING id`).Scan(&operatorOrg))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO users(org_id,username,password_hash,organization_role,role,status) VALUES($1,'data-approver','fixture','platform_admin','platform_admin','active') RETURNING id`, operatorOrg).Scan(&approver))
	approvalRequest := canonicalOperationProbeAuthorizedRequest(operatorOrg, org, approver, auth.RolePlatformAdmin)(http.MethodPost, capabilityPath+"/routing-approvals", fmt.Sprintf(`{"capability_probe_id":%d,"reason":"reviewed exact data revision evidence"}`, successfulProbe.CapabilityProbeID))
	setPath(approvalRequest)
	approvalResponse := httptest.NewRecorder()
	h.ApproveCanonicalModelCapabilityRouting(approvalResponse, approvalRequest)
	require.Equal(t, http.StatusCreated, approvalResponse.Code, approvalResponse.Body.String())
	require.True(t, read().Qualified)
	require.Equal(t, 3, calls, "GET and approval must not repeat the operation or capability Provider call")
	// Exercise the actual HTTP decoder, command owner and sealed DB snapshot
	// with a real nonempty capability decision, not a writer stub or plain Chat.
	var approval modelCapabilityApprovalResult
	require.NoError(t, json.Unmarshal(approvalResponse.Body.Bytes(), &approval))
	approvalIDs := []int64{approval.ApprovalID}
	var reasoningApprovalID int64
	capabilities := []string{"reasoning"}
	if dataFirst {
		capabilities = append(capabilities, "streaming", "tool_choice_auto", "tools")
	}
	for _, capability := range capabilities {
		r := actorRequest(http.MethodPost, capabilityPath+"/probes", fmt.Sprintf(`{"credential_binding_id":%d}`, legacy.Application.Credential.Bindings[0].ID))
		setPath(r)
		r.SetPathValue("capabilityID", capability)
		w := httptest.NewRecorder()
		h.ProbeCanonicalModelCapability(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var observed modelCapabilityProbeResult
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &observed))
		require.True(t, observed.Success)
		r = canonicalOperationProbeAuthorizedRequest(operatorOrg, org, approver, auth.RolePlatformAdmin)(http.MethodPost, capabilityPath+"/routing-approvals", fmt.Sprintf(`{"capability_probe_id":%d,"reason":"exact uncompiled data contract fixture"}`, observed.CapabilityProbeID))
		setPath(r)
		r.SetPathValue("capabilityID", capability)
		w = httptest.NewRecorder()
		h.ApproveCanonicalModelCapabilityRouting(w, r)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var a modelCapabilityApprovalResult
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &a))
		approvalIDs = append(approvalIDs, a.ApprovalID)
		if capability == "reasoning" {
			reasoningApprovalID = a.ApprovalID
		}
	}
	require.Positive(t, reasoningApprovalID)
	probeCalls := calls
	policy := routingpolicy.Default()
	router, err := gateway.NewRouterWithPolicy(pool, policy)
	require.NoError(t, err)
	manager, err := runtimechange.NewManager(pool, router, policy)
	require.NoError(t, err)
	h.SetRuntimeChangeManager(manager)
	authorBody := canonicalDeploymentReleaseAuthoringRequest{
		PublicModelID:           candidate.Application.PublicModel.ID,
		Baseline:                runtimechange.DeploymentReleaseBaseline{Kind: runtimechange.DeploymentReleaseBaselineInitial},
		Selections:              []runtimechange.DeploymentReleaseSelection{{DeploymentID: candidate.Application.Deployment.ID, OperationID: string(modeloperation.IDChatCompletions)}},
		ProfileDefinitionDigest: d.Digest(), PublicContextLimit: 64000, PublicOutputLimit: 4096,
		CapabilityApprovalIDs: approvalIDs, Reason: "seal exact data capability evidence through HTTP",
	}
	{
		// Data operations require pins even when the stable bootstrap is compiled.
		withoutPins := authorBody
		withoutPins.ProfileDefinitionDigest = ""
		withoutPins.PublicContextLimit, withoutPins.PublicOutputLimit = 0, 0
		withoutPins.CapabilityApprovalIDs = nil
		var beforeReleases, beforeReceipts int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM runtime_change_releases`).Scan(&beforeReleases))
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM model_deployment_release_authoring_receipts`).Scan(&beforeReceipts))
		serveCanonicalDeploymentReleaseAuthoring(t, h, actorRequest, withoutPins, "data-http-missing-pins", http.StatusConflict)
		var afterReleases, afterReceipts int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM runtime_change_releases`).Scan(&afterReleases))
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM model_deployment_release_authoring_receipts`).Scan(&afterReceipts))
		require.Equal(t, beforeReleases, afterReleases)
		require.Equal(t, beforeReceipts, afterReceipts)
	}
	{
		// A fully specified new data Release cannot omit the capability
		// implied by its active provider default, even when other pins exist.
		withoutDefault := authorBody
		withoutDefault.CapabilityApprovalIDs = nil
		for _, id := range approvalIDs {
			if id != reasoningApprovalID {
				withoutDefault.CapabilityApprovalIDs = append(withoutDefault.CapabilityApprovalIDs, id)
			}
		}
		type authoringFootprint struct {
			releases, receipts, events, slots int
			lineage                           string
		}
		readFootprint := func() authoringFootprint {
			var state authoringFootprint
			require.NoError(t, pool.QueryRow(ctx, `
SELECT (SELECT COUNT(*) FROM runtime_change_releases WHERE public_model_id=$1),
       (SELECT COUNT(*) FROM model_deployment_release_authoring_receipts WHERE public_model_id=$1),
       (SELECT COUNT(*) FROM runtime_change_events e JOIN runtime_change_releases r ON r.id=e.release_id WHERE r.public_model_id=$1),
       (SELECT COUNT(*) FROM runtime_change_slots WHERE public_model_id=$1),
       COALESCE((SELECT product_lineage_id FROM model_registry WHERE id=$1),'')`, candidate.Application.PublicModel.ID).Scan(
				&state.releases, &state.receipts, &state.events, &state.slots, &state.lineage))
			return state
		}
		before := readFootprint()
		serveCanonicalDeploymentReleaseAuthoring(t, h, actorRequest, withoutDefault, "data-http-missing-default", http.StatusConflict)
		require.Equal(t, before, readFootprint(), "rejected authoring must not seal or mutate lineage")
	}
	sealedReceipt, _ := serveCanonicalDeploymentReleaseAuthoring(t, h, actorRequest, authorBody, "data-http-author", http.StatusCreated)
	sealed, err := releaseexecution.ReadSnapshot(ctx, pool, sealedReceipt.Release.ID)
	require.NoError(t, err)
	require.NotNil(t, sealed)
	require.NoError(t, sealed.ValidateDefinition(d))
	require.Equal(t, d.Digest(), sealed.ProfileDefinitionDigest)
	require.Equal(t, 64000, sealed.PublicContextLimit)
	require.Equal(t, 4096, sealed.PublicOutputLimit)
	require.Len(t, sealed.CapabilityPins, len(approvalIDs))
	pin := sealed.CapabilityPins[0]
	require.Equal(t, candidate.Application.Deployment.ID, pin.DeploymentID)
	require.Equal(t, approval.ApprovalID, pin.ApprovalID)
	require.Equal(t, successfulProbe.CapabilityProbeID, pin.ProbeID)
	require.Equal(t, "function_tools", pin.CapabilityID)
	var probeContractID, probeContractVersion string
	require.NoError(t, pool.QueryRow(ctx, `SELECT probe_contract_id,probe_contract_version FROM model_capability_probes WHERE capability_probe_id=$1`, pin.ProbeID).Scan(&probeContractID, &probeContractVersion))
	require.Equal(t, probeContractID, pin.ProbeContractID)
	require.Equal(t, probeContractVersion, pin.ProbeContractVersion)
	require.NotEmpty(t, pin.BindingDigest)
	require.NotEmpty(t, pin.EvidenceDigest)
	require.NotEmpty(t, pin.SelectorDigest)
	if dataFirst {
		verifyFirstDataGateway(t, h, actorRequest, sealedReceipt.Release, candidate.Application, d, stream)
		assertPublishedRegistryMetadataWithRelease(t, pool, h, actorRequest, candidate.Application.PublicModel.ID)
	}
	replayedRelease, _ := serveCanonicalDeploymentReleaseAuthoring(t, h, actorRequest, authorBody, "data-http-author", http.StatusOK)
	require.True(t, replayedRelease.IdempotencyReplay)
	require.Equal(t, sealedReceipt.Release.ID, replayedRelease.Release.ID)
	_, err = pool.Exec(ctx, `UPDATE provider_credential_bindings SET state_revision=state_revision+1 WHERE id=$1`, legacy.Application.Credential.Bindings[0].ID)
	require.NoError(t, err)
	stale := read()
	require.NotNil(t, stale.LatestProbe)
	require.False(t, stale.LatestProbe.Current)
	require.True(t, stale.Qualified, "credential eligibility remains separate from capability approval")
	_, err = pool.Exec(ctx, `UPDATE provider_connections SET config_revision=config_revision+1 WHERE id=$1`, legacy.Application.Connection.ID)
	require.NoError(t, err)
	stale = read()
	require.False(t, stale.Qualified)
	require.Equal(t, probeCalls, calls)
	// A new command cannot seal stale qualification; a rejected transaction
	// leaves neither another Release nor an authoring receipt.
	var releaseCount, receiptCount int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM runtime_change_releases`).Scan(&releaseCount))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM model_deployment_release_authoring_receipts`).Scan(&receiptCount))
	serveCanonicalDeploymentReleaseAuthoring(t, h, actorRequest, authorBody, "data-http-stale", http.StatusConflict)
	var releaseCountAfter, receiptCountAfter int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM runtime_change_releases`).Scan(&releaseCountAfter))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM model_deployment_release_authoring_receipts`).Scan(&receiptCountAfter))
	require.Equal(t, releaseCount, releaseCountAfter)
	require.Equal(t, receiptCount, receiptCountAfter)
	retained, err := releaseexecution.ReadSnapshot(ctx, pool, sealedReceipt.Release.ID)
	require.NoError(t, err)
	require.Equal(t, sealed, retained, "mutable safety rejection cannot rewrite the sealed interpretation")
	require.Equal(t, probeCalls, calls, "Release authoring and rejection make no Provider request")
	_, err = pool.Exec(ctx, `UPDATE model_deployments SET profile_definition_digest=$2 WHERE id=$1`, legacy.Application.Deployment.ID, d.Digest())
	require.Error(t, err, "cannot retrofit an existing Deployment identity")
}

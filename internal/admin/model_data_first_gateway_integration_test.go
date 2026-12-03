//go:build integration

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/uniroute/unirouter/internal/auth"
	"github.com/uniroute/unirouter/internal/billing"
	"github.com/uniroute/unirouter/internal/enterprisefinance"
	"github.com/uniroute/unirouter/internal/filter"
	"github.com/uniroute/unirouter/internal/gateway"
	"github.com/uniroute/unirouter/internal/guardrail"
	"github.com/uniroute/unirouter/internal/middleware"
	"github.com/uniroute/unirouter/internal/modelauthz"
	"github.com/uniroute/unirouter/internal/modelexecution"
	"github.com/uniroute/unirouter/internal/modeloperation"
	"github.com/uniroute/unirouter/internal/modelprofile"
	"github.com/uniroute/unirouter/internal/modelrouting"
	"github.com/uniroute/unirouter/internal/models"
	"github.com/uniroute/unirouter/internal/outbox"
	"github.com/uniroute/unirouter/internal/payloadpolicy"
	"github.com/uniroute/unirouter/internal/routingpolicy"
	"github.com/uniroute/unirouter/internal/runtimechange"
	"github.com/uniroute/unirouter/internal/runtimegeneration"
	"github.com/uniroute/unirouter/internal/schemaauthority"
)

// Continue the actual create/Probe/Approval/authoring test through formal Slot,
// preflight and real Relay/coordinator/billing owners. Only the upstream transport
// is a fixture. No raw Slot/Release write or simulated settlement is used.
func verifyFirstDataGateway(t *testing.T, h *Handler, actor func(string, string, string) *http.Request,
	release runtimechange.DeploymentRelease, application canonicalModelApplication,
	definition modelprofile.Definition, stream []byte, afterFirstDispatch ...func()) {
	t.Helper()
	ctx := t.Context()
	pool, ok := h.db.(*pgxpool.Pool)
	require.True(t, ok)
	org, err := resolveActorOrganization(actor(http.MethodGet, "/", "").Context(), 0)
	require.NoError(t, err)
	manifest := runtimegeneration.CurrentManifest(schemaauthority.SupportedSchemaHeads())
	wire, err := manifest.CanonicalBytes()
	require.NoError(t, err)
	digest, err := manifest.Digest()
	require.NoError(t, err)
	identity := runtimegeneration.Identity{Instance: "uri_" + strings.Repeat("d", 32), Artifact: "sha256:" + strings.Repeat("d", 64)}
	_, err = pool.Exec(ctx, `INSERT INTO runtime_support_manifests(artifact_digest,manifest_digest,canonical_bytes) VALUES($1,$2,$3)`, identity.Artifact, digest, wire)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO runtime_generations(instance_id,artifact_digest,compatibility_epoch,schema_head,state,ingress_state,lease_expires_at) VALUES($1,$2,$3,$4,'serving','receiving',clock_timestamp()+interval '1 hour')`, identity.Instance, identity.Artifact, runtimegeneration.CompatibilityEpoch, schemaauthority.LatestSupportedMigration)
	require.NoError(t, err)
	_, _ = serveCanonicalLifecycleMutation(t, h, actor, release.ReleaseRef, "activate-initial", fmt.Sprintf(`{"expected_release_version":%d,"reason":"uncompiled data first activation fixture"}`, release.Version), "data-first-activate", h.ActivateInitialCanonicalDeploymentLifecycle, http.StatusOK)
	const fixtureKey = "synthetic-data-first-project"
	const keyHashSecret = "data-first-owned-project-key-hash"
	paid := os.Getenv("TEST_UR_NONZERO_PROJECT_QUOTE") == "1"
	var keyID, project int64
	if paid {
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO projects(org_id,name,slug,status,budget_period)
			VALUES($1,'text-price-project','text-price-project','active','none') RETURNING id`, org).Scan(&project))
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO api_keys(org_id,project_id,name,key_prefix,key_hash,status)
			VALUES($1,$2,'data-first-fixture','data-first',$3,'active') RETURNING id`, org, project,
			auth.HashAPIKey(fixtureKey, keyHashSecret)).Scan(&keyID))
		_, err := pool.Exec(ctx, `INSERT INTO wallets(org_id,balance_micros,currency) VALUES($1,1000000,'CNY')`, org)
		require.NoError(t, err)
		price, err := enterprisefinance.NewPostgresStore(pool)
		require.NoError(t, err)
		var components []enterprisefinance.RateComponent
		for meter, micros := range map[string]string{
			enterprisefinance.MeterInputTokens: "2000000", enterprisefinance.MeterOutputTokens: "4000000",
			enterprisefinance.MeterCacheReadTokens: "1000000", enterprisefinance.MeterCacheCreationTokens: "3000000",
		} {
			components = append(components, enterprisefinance.RateComponent{Meter: meter, UnitQuantity: "1000000",
				Amount: enterprisefinance.Amount{ValueMinor: micros, Currency: "CNY", Scale: 1_000_000}})
		}
		_, err = price.CreateCustomerPriceTable(ctx, enterprisefinance.CustomerPriceTable{
			OrgID: org, Ref: "synthetic-text-project-price", Version: 1, EffectiveFrom: time.Now().Add(-time.Hour),
			Entries: []enterprisefinance.CustomerPriceEntry{{PublicModel: application.PublicModel.ModelName,
				Operation: modeloperation.IDChatCompletions, Components: components}},
		}, "user:test-text-price-author")
		require.NoError(t, err)
		require.NoError(t, price.ApproveCustomerPriceTable(ctx, org, "synthetic-text-project-price", 1, "user:test-text-price-reviewer"))
		_, err = price.BindCustomerPriceTable(ctx, enterprisefinance.CustomerPriceBinding{OrgID: org, ProjectID: project,
			TableRef: "synthetic-text-project-price", TableVersion: 1}, 0, "user:test-text-price-reviewer")
		require.NoError(t, err)
	} else {
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO api_keys(org_id,name,key_prefix,key_hash,status) VALUES($1,'data-first-fixture','data-first',repeat('a',64),'active') RETURNING id`, org).Scan(&keyID))
	}
	bill := billing.NewBilling(pool, nil).WithMode(billing.BillingModeCostObservation)
	if paid {
		bill.WithMode(billing.BillingModePrepaidEnforced).WithRequestPricingAuthority(billing.RequestPricingAuthorityCustomerStandard)
	}
	journal, err := outbox.New(pool, outbox.DefaultOptions())
	require.NoError(t, err)
	bill.SetOutbox(journal)
	for _, event := range []string{outbox.EventBillingUsagePrepared, outbox.EventBillingSettled, outbox.EventBillingUsagePreparedV1, outbox.EventBillingSettledV1} {
		require.NoError(t, journal.RegisterHandler(event, bill.ProcessUsageJournalEvent))
	}
	planner, err := modelrouting.NewPlanner(pool, routingpolicy.Default())
	require.NoError(t, err)
	coordinator, err := modelexecution.New(pool, bill, modelexecution.DefaultConfig())
	require.NoError(t, err)
	relay := gateway.NewRelay(pool, nil, nil, bill, nil, h.encKey)
	require.NoError(t, relay.SetModelExecutionRuntime(modelrouting.ModeCanonical, planner, coordinator, routingpolicy.Default()))
	guard, err := guardrail.NewService(pool, filter.NewDFAFilter(nil), []byte("data-first-guardrail-secret"), guardrail.DefaultOptions())
	require.NoError(t, err)
	relay.SetGuardrail(guard)
	resolver, err := middleware.NewClientIPResolver(nil)
	require.NoError(t, err)
	keyAuth := middleware.GatewayAuthWithAgentCapabilitiesAndClientIP(pool, keyHashSecret, nil, resolver)
	if paid {
		evaluator, err := modelauthz.NewEvaluator(pool, "integration")
		require.NoError(t, err)
		relay.SetModelAuthorization(evaluator)
	}
	calls := 0
	relay.SetProviderHTTPDoer(canonicalOperationProbeDoerFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, strings.TrimRight(application.Connection.BaseURL, "/")+"/chat/completions", r.URL.String())
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, definition.Profile().UpstreamModelIDs[0], body["model"])
		if definition.Profile().Provider == "deepseek" {
			require.NotContains(t, body, "tool_choice")
			require.NotContains(t, body, "thinking")
			require.NotContains(t, body, "reasoning_effort")
		}
		require.Equal(t, true, body["stream"])
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(string(stream)))}, nil
	}))
	body := fmt.Sprintf(`{"model":%q,"stream":true,"stream_options":{"include_usage":true},"max_tokens":1024,"tool_choice":"auto","messages":[{"role":"user","content":"call unirouter_probe_echo"}],"tools":[{"type":"function","function":{"name":"unirouter_probe_echo","description":"echo fixture","parameters":{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}}}]}`, application.PublicModel.ModelName)
	invoke := func(handle http.HandlerFunc, id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		requestCtx := runtimegeneration.WithIdentity(r.Context(), identity)
		if paid {
			r.Header.Set("Authorization", "Bearer "+fixtureKey)
		} else {
			requestCtx = context.WithValue(requestCtx, middleware.CtxOrgID, org)
			requestCtx = context.WithValue(requestCtx, middleware.CtxKeyID, keyID)
			requestCtx = context.WithValue(requestCtx, middleware.CtxAPIKey, &models.ApiKey{ID: keyID, OrgID: org, Status: "active"})
			requestCtx = context.WithValue(requestCtx, middleware.CtxModelAlias, application.PublicModel.ModelName)
			requestCtx = modelauthz.WithDecision(requestCtx, modelauthz.Decision{ContractVersion: modelauthz.ContractVersion, Allowed: true, Endpoint: "/v1/chat/completions", RequestedModel: application.PublicModel.ModelName, ResolvedModel: application.PublicModel.ModelName, RuntimeMutation: "none"})
		}
		r = r.WithContext(requestCtx)
		r.Header.Set(middleware.IdempotencyKeyHeader, id)
		budget := payloadpolicy.MustNewBudget(payloadpolicy.DefaultLimits())
		guarded := payloadpolicy.RequestMiddleware(budget, payloadpolicy.ProfileChatRequest, middleware.GetOrgIDFromContext)(middleware.StrictJSONIngress(handle))
		if paid {
			guarded = keyAuth(guarded)
		}
		w := httptest.NewRecorder()
		middleware.OperationIdentityWithSecret("data-first-operation-secret")(guarded).ServeHTTP(w, r)
		return w
	}
	preflight := invoke(relay.HandleChatPreflight, "data-first-preflight")
	require.Equal(t, http.StatusOK, preflight.Code, preflight.Body.String())
	require.Contains(t, preflight.Body.String(), `"locally_admissible":true`)
	require.Contains(t, preflight.Body.String(), definition.Profile().ID)
	require.Equal(t, 0, calls)
	var attemptCount int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM billing_provider_attempts WHERE org_id=$1`, org).Scan(&attemptCount))
	require.Zero(t, attemptCount)
	result := invoke(relay.HandleChatCompletion, "data-first-stream")
	require.Equal(t, http.StatusOK, result.Code, result.Body.String())
	require.Contains(t, result.Body.String(), "[DONE]")
	require.Equal(t, 1, calls)
	_, err = journal.DrainOnce(ctx)
	require.NoError(t, err)
	requestID := result.Header().Get("X-Request-ID")
	require.NotEmpty(t, requestID)
	var releaseID int64
	var state, instance, snapshot string
	require.NoError(t, pool.QueryRow(ctx, `SELECT route_runtime_release_id,state,runtime_instance_id,execution_snapshot_hash FROM billing_provider_attempts WHERE request_id=$1`, requestID).Scan(&releaseID, &state, &instance, &snapshot))
	require.Equal(t, release.ID, releaseID)
	require.Equal(t, "settled", state)
	require.Equal(t, identity.Instance, instance)
	require.NotEmpty(t, snapshot)
	if paid {
		var input, uncached, output, read, write, charged int64
		var quoteVersion, quoteRef string
		require.NoError(t, pool.QueryRow(ctx, `SELECT f.prompt_tokens,f.uncached_prompt_tokens,f.completion_tokens,
			f.cache_read_tokens,f.cache_creation_tokens,f.charged_cost_micros,f.pricing_version,
			q.receipt#>>'{selection,binding,table_ref}'
			FROM freeze_idempotency f JOIN customer_charge_quote_receipts q USING(org_id,request_id)
			WHERE f.org_id=$1 AND f.project_id=$2 AND f.request_id=$3 AND f.status='settled'`,
			org, project, requestID).Scan(&input, &uncached, &output, &read, &write, &charged, &quoteVersion, &quoteRef))
		require.Equal(t, []int64{100, 90, 20, 10, 0, 270}, []int64{input, uncached, output, read, write, charged})
		require.Equal(t, input, uncached+read+write)
		require.Equal(t, charged, uncached*2+read+write*3+output*4)
		require.Contains(t, string(stream), `"completion_tokens_details":{"reasoning_tokens":5}`)
		require.Equal(t, "synthetic-text-project-price", quoteRef)
		var moneyAmount, frozen, spent int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT t.amount_micros,w.frozen_micros,w.total_spent_micros
			FROM transactions t JOIN wallets w USING(org_id) WHERE t.org_id=$1 AND t.request_id=$2 AND t.type='settle'`,
			org, requestID).Scan(&moneyAmount, &frozen, &spent))
		require.Equal(t, []int64{charged, 0, charged}, []int64{moneyAmount, frozen, spent})
		if dir := os.Getenv("CANONICAL_TEXT_PRICE_EVIDENCE_DIR"); dir != "" {
			body, err := json.MarshalIndent(map[string]any{"synthetic_provider": true, "ordinary_route": "/v1/chat/completions",
				"provider": definition.Profile().Provider, "upstream_model": definition.Profile().UpstreamModelIDs[0],
				"org_id": org, "project_id": project, "request_id": requestID, "actual_provider_posts": calls,
				"terminal": "settled", "currency": "CNY", "charged_cost_micros": "270", "price_table_ref": quoteRef,
				"quote_version": quoteVersion, "provider_prompt_tokens": input, "uncached_input_tokens": uncached, "output_tokens": output,
				"cache_read_tokens": read, "cache_creation_billed_tokens": write, "raw_completion_reasoning_tokens": 5, "reasoning_additional_customer_micros": 0,
				"customer_component_micros": map[string]int64{"uncached_input": uncached * 2, "cache_read": read, "cache_creation": write * 3, "output": output * 4}}, "", "  ")
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "glm-53-customer-quote.json"), body, 0600))
		}
		return
	}
	for query, expected := range map[string]int{
		`SELECT count(*) FROM billing_provider_attempts WHERE request_id=$1`:                                  1,
		`SELECT count(*) FROM billing_observation_receipts WHERE request_id=$1 AND terminal_status='settled'`: 1,
		`SELECT count(*) FROM request_delivery_receipts WHERE request_id=$1 AND outcome='completed'`:          1,
		`SELECT count(*) FROM usage_finalization_journal WHERE request_id=$1 AND event_type='settled'`:        1,
	} {
		var count int
		require.NoError(t, pool.QueryRow(ctx, query, requestID).Scan(&count))
		require.Equal(t, expected, count, query)
	}
	if len(afterFirstDispatch) > 0 {
		afterFirstDispatch[0]()
		again := invoke(relay.HandleChatCompletion, "data-first-after-declaration-change")
		require.Equal(t, http.StatusOK, again.Code, again.Body.String())
		require.Contains(t, again.Body.String(), "[DONE]")
		require.Equal(t, 2, calls)
		_, err = journal.DrainOnce(ctx)
		require.NoError(t, err)
		var repeatedRelease int64
		var repeatedState string
		require.NoError(t, pool.QueryRow(ctx, `SELECT route_runtime_release_id,state FROM billing_provider_attempts WHERE request_id=$1`, again.Header().Get("X-Request-ID")).Scan(&repeatedRelease, &repeatedState))
		require.Equal(t, release.ID, repeatedRelease)
		require.Equal(t, "settled", repeatedState)
	}

}

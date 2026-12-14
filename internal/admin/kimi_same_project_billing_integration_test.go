//go:build integration

package admin

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/uniroute/unirouter/internal/auth"
	"github.com/uniroute/unirouter/internal/billing"
	"github.com/uniroute/unirouter/internal/completedfeed"
	"github.com/uniroute/unirouter/internal/filter"
	"github.com/uniroute/unirouter/internal/gateway"
	"github.com/uniroute/unirouter/internal/guardrail"
	"github.com/uniroute/unirouter/internal/middleware"
	"github.com/uniroute/unirouter/internal/migrate"
	"github.com/uniroute/unirouter/internal/modelauthz"
	publication "github.com/uniroute/unirouter/internal/modelcapabilitypublication"
	qualification "github.com/uniroute/unirouter/internal/modelcapabilityqualification"
	"github.com/uniroute/unirouter/internal/modelexecution"
	"github.com/uniroute/unirouter/internal/modeloperation"
	"github.com/uniroute/unirouter/internal/modelprofile"
	"github.com/uniroute/unirouter/internal/modelrouting"
	"github.com/uniroute/unirouter/internal/outbox"
	"github.com/uniroute/unirouter/internal/payloadpolicy"
	"github.com/uniroute/unirouter/internal/routingpolicy"
	"github.com/uniroute/unirouter/internal/runtimechange"
	"github.com/uniroute/unirouter/internal/runtimegeneration"
	"github.com/uniroute/unirouter/internal/schemaauthority"
	"github.com/uniroute/unirouter/internal/testutil"
	"golang.org/x/crypto/bcrypt"
)

const localTextJWT = "kimi-text-fixture-session-secret"
const localTextKeyHash = "kimi-text-fixture-key-hash-secret"

// One shared organization, project, wallet and forward-only Completed V1 cursor.
// Provider response bytes are synthetic. Bundle, slot, billing, account membership,
// feed and call-log records are written and read by the original owners.
func TestCurrentKimiAndGLMProjectBillingWithOriginalCompletedFeedIntegration(t *testing.T) {
	ctx := t.Context()
	pool := testutil.SetupMigratedThroughTestDB(t, schemaauthority.CustomerStandardPricingHead)
	dir := testutil.MigrationsDir(t)
	require.NoError(t, migrate.RunExisting(ctx, pool, dir))
	var org, project, author, financeAuthor, financeApprover, platform, approver, viewer, outsider int64
	newOrg := func(name, kind string) int64 {
		var id int64
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO orgs(name,status,org_type) VALUES($1,'active',$2) RETURNING id`, name, kind).Scan(&id))
		return id
	}
	newUser := func(scope int64, name, role string) int64 {
		var id int64
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO users(org_id,username,password_hash,organization_role,role,status)
			VALUES($1,$2,'synthetic-fixture',$3,$3,'active') RETURNING id`, scope, name, role).Scan(&id))
		return id
	}
	org = newOrg("kimi-text-customer", "customer")
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO projects(org_id,name,slug,status,budget_period)
		VALUES($1,'Kimi text fixture','kimi-text','active','none') RETURNING id`, org).Scan(&project))
	author = newUser(org, "kimi-text-customer-admin", auth.RoleOrgAdmin)
	financeAuthor, financeApprover = newUser(org, "kimi-text-finance-author", auth.RoleBillingAdmin), newUser(org, "kimi-text-finance-reader", auth.RoleBillingAdmin)
	platform = newOrg("kimi-text-platform", "platform")
	approver = newUser(platform, "kimi-text-platform-admin", auth.RolePlatformAdmin)
	viewer, outsider = newUser(org, "kimi-text-project-viewer", auth.RoleMember), newUser(org, "kimi-text-outsider", auth.RoleMember)
	_, err := pool.Exec(ctx, `INSERT INTO wallets(org_id,balance_micros,currency) VALUES($1,1000000,'CNY')`, org)
	require.NoError(t, err)
	require.Equal(t, []int64{2, 2}, []int64{org, project})

	h := NewHandlerWithAPIKeyHashSecret(pool, localTextJWT, localTextKeyHash, []byte("0123456789abcdef01234567"), nil)
	memberMux := http.NewServeMux()
	memberMux.HandleFunc("PUT /api/v1/projects/{id}/members/{user_id}", h.UpsertProjectMember)
	memberRoute := middleware.AdminAuth(pool, localTextJWT)(middleware.CustomerContext(pool)(memberMux))
	memberRequest := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/v1/projects/%d/members/%d", project, viewer), strings.NewReader(`{"role":"project_viewer"}`))
	memberRequest.Header.Set("Authorization", "Bearer "+testutil.MustAdminSessionJWT(t, ctx, pool, author, org, auth.RoleOrgAdmin, localTextJWT))
	memberResponse := httptest.NewRecorder()
	memberRoute.ServeHTTP(memberResponse, memberRequest)
	require.Equal(t, http.StatusOK, memberResponse.Code, memberResponse.Body.String())
	actor := canonicalApplicationAuthorizedRequest(org, author)
	operator := canonicalOperationProbeAuthorizedRequest(platform, org, approver, auth.RolePlatformAdmin)
	manifest := runtimegeneration.CurrentManifest(schemaauthority.SupportedSchemaHeads())
	manifestWire, err := manifest.CanonicalBytes()
	require.NoError(t, err)
	manifestDigest, err := manifest.Digest()
	require.NoError(t, err)
	identity := runtimegeneration.Identity{Instance: "uri_" + strings.Repeat("d", 32), Artifact: "sha256:" + strings.Repeat("d", 64)}
	_, err = pool.Exec(ctx, `INSERT INTO runtime_support_manifests(artifact_digest,manifest_digest,canonical_bytes) VALUES($1,$2,$3)`, identity.Artifact, manifestDigest, manifestWire)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO runtime_generations(instance_id,artifact_digest,compatibility_epoch,schema_head,state,ingress_state,lease_expires_at)
		VALUES($1,$2,$3,$4,'serving','receiving',clock_timestamp()+interval '1 hour')`, identity.Instance, identity.Artifact, runtimegeneration.CompatibilityEpoch, schemaauthority.LatestSupportedMigration)
	require.NoError(t, err)
	definitions := publishCurrentKimiFixtureDefinitions(t, pool, dir)
	policy := routingpolicy.Default()
	router, err := gateway.NewRouterWithPolicy(pool, policy)
	require.NoError(t, err)
	manager, err := runtimechange.NewManager(pool, router, policy)
	require.NoError(t, err)
	h.SetRuntimeChangeManager(manager)

	profiles := []struct {
		model, provider, origin              string
		input, hit, write, output, reasoning int64
	}{
		{"kimi-k3.1-pro", "kimi", "https://api.moonshot.cn/v1", 309, 0, 256, 101, 71},
		{"kimi-k3.1-pro-highspeed", "kimi", "https://api.moonshot.cn/v1", 580, 256, 256, 91, 61},
		{"kimi-k3", "kimi", "https://api.moonshot.cn/v1", 315, 256, 0, 45, 30},
		{"glm-5.3", "glm", "https://open.bigmodel.cn/api/paas/v4", 100, 10, 0, 20, 5},
	}
	releases := make(map[string]runtimechange.DeploymentRelease, len(profiles))
	for _, target := range profiles {
		definition := definitions[target.model]
		require.NotEmpty(t, definition.Digest(), target.model)
		releases[target.model] = activateCurrentTextFixtureRelease(t, pool, h, actor, operator, target.model, target.provider, target.origin, definition)
	}
	applyCurrentTextFixturePrices(t, h, pool, org, project, financeAuthor, financeApprover, []string{profiles[0].model, profiles[1].model, profiles[2].model, profiles[3].model})

	const projectKey = "synthetic-kimi-text-project-key"
	_, err = pool.Exec(ctx, `INSERT INTO api_keys(org_id,project_id,name,key_prefix,key_hash,status)
		VALUES($1,$2,'kimi-text-project','test',$3,'active')`, org, project, auth.HashAPIKey(projectKey, localTextKeyHash))
	require.NoError(t, err)
	sourceInstance := fmt.Sprintf("kimi-text-m4-%x", sha256.Sum256([]byte(pool.Config().ConnConfig.Database)))[:29]
	feed, err := completedfeed.NewService(pool, localTextKeyHash, sourceInstance, true)
	require.NoError(t, err)
	h.SetCompletedFeedController(feed)
	readFeed := createCurrentTextFixtureFeed(t, h, pool, org, project, approver, feed)
	bootstrap := readFeed("")
	var start completedfeed.FeedPage
	require.NoError(t, json.Unmarshal(bootstrap, &start))
	require.Equal(t, sourceInstance, start.SourceInstance)
	require.Empty(t, start.Items)
	require.NotEmpty(t, start.NextCursor)
	writeCurrentTextFixtureEvidence(t, "completed-bootstrap.json", bootstrap)

	bill := billing.NewBilling(pool, nil).WithMode(billing.BillingModePrepaidEnforced).WithRequestPricingAuthority(billing.RequestPricingAuthorityCustomerStandard)
	bill.SetTerminalMaterializer(feed)
	journal, err := outbox.New(pool, outbox.DefaultOptions())
	require.NoError(t, err)
	bill.SetOutbox(journal)
	for _, event := range []string{outbox.EventBillingUsagePrepared, outbox.EventBillingSettled, outbox.EventBillingUsagePreparedV1, outbox.EventBillingSettledV1, outbox.EventBillingCancelled, outbox.EventBillingCancelledV1} {
		require.NoError(t, journal.RegisterHandler(event, bill.ProcessUsageJournalEvent))
	}
	planner, err := modelrouting.NewPlanner(pool, policy)
	require.NoError(t, err)
	attempts := &kimiCompetingAttemptLedger{Billing: bill}
	coordinator, err := modelexecution.New(pool, attempts, modelexecution.DefaultConfig())
	require.NoError(t, err)
	relay := gateway.NewRelay(pool, nil, nil, bill, nil, h.encKey)
	require.NoError(t, relay.SetModelExecutionRuntime(modelrouting.ModeCanonical, planner, coordinator, policy))
	evaluator, err := modelauthz.NewEvaluator(pool, "integration")
	require.NoError(t, err)
	relay.SetModelAuthorization(evaluator)
	guard, err := guardrail.NewService(pool, filter.NewDFAFilter(nil), []byte("kimi-text-fixture-guardrail-secret"), guardrail.DefaultOptions())
	require.NoError(t, err)
	relay.SetGuardrail(guard)
	resolver, err := middleware.NewClientIPResolver(nil)
	require.NoError(t, err)
	callGateway := func(handler http.HandlerFunc, path, payload, intent string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+projectKey)
		r.Header.Set(middleware.ChatUpstreamAttemptsHeader, "1")
		r.Header.Set(middleware.IdempotencyKeyHeader, intent)
		r = r.WithContext(runtimegeneration.WithIdentity(r.Context(), identity))
		w := httptest.NewRecorder()
		if path == "/v1/chat/completions/preflight" {
			// Same fixed operation mapping as the production preflight mount.
			r.URL.Path, r.URL.RawPath = "/v1/chat/completions", ""
		}
		retain := payloadpolicy.RequestMiddleware(payloadpolicy.MustNewBudget(payloadpolicy.DefaultLimits()), payloadpolicy.ProfileChatRequest, middleware.GetOrgIDFromContext)
		authenticate := middleware.GatewayAuthWithAgentCapabilitiesAndClientIP(pool, localTextKeyHash, nil, resolver)
		guarded := middleware.StrictJSONIngress(middleware.UpstreamAttemptPolicy(handler))
		middleware.OperationIdentityWithSecret("kimi-text-fixture-operation")(middleware.GatewayAuthAcrossBufferedBody(authenticate, retain)(guarded)).ServeHTTP(w, r)
		return w
	}

	var browserCases []localTextViewerCase
	for _, record := range profiles {
		t.Run(record.model, func(t *testing.T) {
			const prompt = "Reply with OK."
			const maxOutput = 128
			outputField := "max_tokens"
			if record.provider == "kimi" {
				outputField = "max_completion_tokens"
			}
			sentCount := 0
			var sentJSONSHA, providerResponseID string
			relay.SetProviderHTTPDoer(canonicalOperationProbeDoerFunc(func(req *http.Request) (*http.Response, error) {
				sentCount++
				require.Equal(t, http.MethodPost, req.Method)
				require.Equal(t, record.origin+"/chat/completions", req.URL.String())
				require.Nil(t, req.GetBody)
				wire, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				sentJSONSHA = fmt.Sprintf("%x", sha256.Sum256(wire))
				var body map[string]any
				require.NoError(t, json.Unmarshal(wire, &body))
				require.Equal(t, record.model, body["model"])
				require.EqualValues(t, maxOutput, body[outputField])
				require.Equal(t, true, body["stream"])
				require.NotContains(t, body, "prompt_cache_options")
				require.NotContains(t, body, "tools")
				providerResponseID = "chatcmpl-fixture-" + record.model
				return currentTextFixtureSSEResponse(record.model, providerResponseID, record.input, record.hit, record.write, record.output, record.reasoning, false), nil
			}))
			body, err := json.Marshal(map[string]any{"model": record.model, "messages": []map[string]string{{"role": "user", "content": prompt}}, "stream": true,
				"stream_options": map[string]bool{"include_usage": true}, outputField: maxOutput})
			require.NoError(t, err)
			if record.provider == "kimi" {
				// The current published contract admits implicit default cache; a
				// future 1h mode needs a single frozen TTL-specific price authority.
				explicit := strings.TrimSuffix(string(body), "}") + `,"prompt_cache_options":{"mode":"implicit","ttl":"1h"}}`
				got := callGateway(relay.HandleChatPreflight, "/v1/chat/completions/preflight", explicit, "kimi-text-"+record.model)
				require.Equal(t, http.StatusOK, got.Code, got.Body.String())
				require.Contains(t, got.Body.String(), `"locally_admissible":false`)
				require.NotContains(t, got.Body.String(), `"unsupported_output_parameter"`)
				require.Zero(t, sentCount)
			}
			preflight := callGateway(relay.HandleChatPreflight, "/v1/chat/completions/preflight", string(body), "kimi-text-"+record.model)
			require.Equal(t, http.StatusOK, preflight.Code, preflight.Body.String())
			require.Contains(t, preflight.Body.String(), `"locally_admissible":true`)
			require.Zero(t, sentCount)
			var healthWrites int
			if record.model == "kimi-k3" {
				attempts.before = func(ctx context.Context, deploymentID int64) error {
					healthWrites++
					return kimiFixtureCompetingHealthWrite(ctx, pool, deploymentID)
				}
			}
			result := callGateway(relay.HandleChatCompletion, "/v1/chat/completions", string(body), "kimi-text-"+record.model)
			attempts.before = nil
			if record.model == "kimi-k3" {
				require.Equal(t, 1, healthWrites, "health write must not consume the serialization retry")
			}
			require.Equal(t, http.StatusOK, result.Code, result.Body.String())
			require.Contains(t, result.Body.String(), `"content":"OK"`)
			require.Contains(t, result.Body.String(), "[DONE]")
			require.Equal(t, 1, sentCount)
			_, err = journal.DrainOnce(ctx)
			require.NoError(t, err)
			requestID := result.Header().Get("X-Request-ID")
			require.NotEmpty(t, requestID)
			require.NotEqual(t, providerResponseID, requestID)
			uncached := record.input - record.hit - record.write
			// Approved project fixture price (micro-CNY per token): input 2,
			// cache read 1, cache write 3, output 4. Reasoning is inside output.
			want := uncached*2 + record.hit + record.write*3 + record.output*4
			var input, noncached, hit, written, output, charged, logID, releaseID, settlements int64
			var source, pricingVersion string
			require.NoError(t, pool.QueryRow(ctx, `SELECT f.prompt_tokens,f.uncached_prompt_tokens,f.cache_read_tokens,
				f.cache_creation_tokens,f.completion_tokens,f.charged_cost_micros,f.usage_source,f.pricing_version,
				l.id,a.route_runtime_release_id,(SELECT count(*) FROM transactions t WHERE t.org_id=f.org_id AND t.request_id=f.request_id AND t.type='settle' AND t.amount_micros=f.charged_cost_micros)
				FROM freeze_idempotency f JOIN call_logs l USING(org_id,request_id)
				JOIN billing_provider_attempts a USING(org_id,request_id)
				WHERE f.org_id=$1 AND f.project_id=$2 AND f.request_id=$3 AND f.status='settled' AND a.state='settled'`, org, project, requestID).
				Scan(&input, &noncached, &hit, &written, &output, &charged, &source, &pricingVersion, &logID, &releaseID, &settlements))
			require.Equal(t, []int64{record.input, uncached, record.hit, record.write, record.output, want, releases[record.model].ID, 1},
				[]int64{input, noncached, hit, written, output, charged, releaseID, settlements})
			require.Equal(t, "upstream", source)
			viewerWire := readCurrentTextFixtureViewer(t, h, pool, org, project, viewer, outsider, logID, requestID, want)
			writeCurrentTextFixtureEvidence(t, record.model+"-viewer.json", viewerWire)
			browserCases = append(browserCases, localTextViewerCase{RequestID: requestID, Model: record.model, CostMicros: strconv.FormatInt(want, 10)})
			recordWire, err := json.MarshalIndent(map[string]any{
				"source_instance": sourceInstance, "org_id": org, "project_id": project, "request_id": requestID,
				"upstream_model": record.model, "profile_definition_digest": definitions[record.model].Digest(),
				"profile_id": definitions[record.model].Profile().ID, "profile_version": definitions[record.model].Profile().Version, "terminal": "settled",
				"prompt_tokens": input, "uncached_prompt_tokens": noncached, "cache_read_tokens": hit, "cache_creation_tokens": written,
				"completion_tokens": output, "total_tokens": input + output, "reasoning_tokens_in_output": record.reasoning,
				"charged_cost_micros": strconv.FormatInt(charged, 10), "currency": "CNY", "pricing_version": pricingVersion,
				"provider_usage_source": source, "physical_fixture_posts": sentCount, "upstream_request_sha256": sentJSONSHA,
				"provider_fixture_response_id": providerResponseID, "output_limit": maxOutput, "wallet_settlement_count": settlements,
			}, "", "  ")
			require.NoError(t, err)
			writeCurrentTextFixtureEvidence(t, record.model+"-settlement.json", recordWire)
		})
		if t.Failed() {
			t.FailNow()
		}
	}
	page := readFeed(start.NextCursor)
	var end completedfeed.FeedPage
	require.NoError(t, json.Unmarshal(page, &end))
	require.Equal(t, sourceInstance, end.SourceInstance)
	require.False(t, end.HasMore)
	require.Len(t, end.Items, len(profiles))
	var sum int64
	for i, item := range end.Items {
		model := profiles[i]
		var snapshot completedfeed.Snapshot
		require.NoError(t, json.Unmarshal(item.Snapshot, &snapshot))
		require.Equal(t, []int64{org, project}, []int64{snapshot.OrgID, snapshot.ProjectID})
		require.Equal(t, model.model, snapshot.Usage.Model)
		require.Equal(t, item.RequestID, snapshot.RequestID)
		require.Equal(t, "settled", snapshot.Terminal.Status)
		require.Equal(t, "CNY", snapshot.Money.Currency)
		var amount int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT amount_micros FROM transactions WHERE org_id=$1 AND request_id=$2 AND type='settle'`, org, snapshot.RequestID).Scan(&amount))
		require.Equal(t, strconv.FormatInt(amount, 10), snapshot.Money.ChargedCostMicros)
		sum += amount
	}
	var available, frozen, spent int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT balance_micros,frozen_micros,total_spent_micros FROM wallets WHERE org_id=$1`, org).Scan(&available, &frozen, &spent))
	require.Equal(t, []int64{1000000 - sum, 0, sum}, []int64{available, frozen, spent})
	wallet, err := json.Marshal(map[string]any{"source_instance": sourceInstance, "org_id": org, "project_id": project, "currency": "CNY",
		"opening_balance_micros": "1000000", "closing_balance_micros": strconv.FormatInt(available, 10),
		"frozen_micros": strconv.FormatInt(frozen, 10), "spent_micros": strconv.FormatInt(spent, 10)})
	require.NoError(t, err)
	writeCurrentTextFixtureEvidence(t, "wallet.json", wallet)
	writeCurrentTextFixtureEvidence(t, "completed-page.json", page)
	empty := readFeed(end.NextCursor)
	var replayEnd completedfeed.FeedPage
	require.NoError(t, json.Unmarshal(empty, &replayEnd))
	require.Empty(t, replayEnd.Items)
	require.Equal(t, end.NextCursor, replayEnd.NextCursor)
	writeCurrentTextFixtureEvidence(t, "completed-after.json", empty)
	verifyCurrentTextFixtureBrowser(t, h, pool, org, project, author, viewer, browserCases)

	t.Run("reject_newer_failed_probe", func(t *testing.T) {
		var competingWrites, sentCount int
		attempts.before = func(ctx context.Context, deploymentID int64) error {
			competingWrites++
			return kimiFixtureCompetingFailedProbe(ctx, pool, deploymentID)
		}
		defer func() { attempts.before = nil }()
		relay.SetProviderHTTPDoer(canonicalOperationProbeDoerFunc(func(_ *http.Request) (*http.Response, error) {
			sentCount++
			return nil, fmt.Errorf("a newer failed probe must prevent dispatch")
		}))
		result := callGateway(relay.HandleChatCompletion, "/v1/chat/completions",
			`{"model":"kimi-k3","messages":[{"role":"user","content":"Reply with OK."}],"stream":true,"stream_options":{"include_usage":true},"max_completion_tokens":128}`,
			"kimi-text-latest-probe-race")
		require.Equal(t, http.StatusServiceUnavailable, result.Code, result.Body.String())
		require.Equal(t, 1, competingWrites)
		require.Zero(t, sentCount)
		requestID := result.Header().Get("X-Request-ID")
		require.NotEmpty(t, requestID)
		_, err := journal.DrainOnce(ctx)
		require.NoError(t, err)
		var reserveState string
		var reserved, refund, cancelled, settled, providerAttempts int64
		require.NoError(t, pool.QueryRow(ctx, `
SELECT f.status,f.frozen_amount_micros,COALESCE(f.refund_amount_micros,0),
       (SELECT count(*) FROM transactions x WHERE x.org_id=f.org_id AND x.request_id=f.request_id AND x.type='cancel' AND x.amount_micros=f.frozen_amount_micros),
       (SELECT count(*) FROM transactions x WHERE x.org_id=f.org_id AND x.request_id=f.request_id AND x.type='settle'),
       (SELECT count(*) FROM billing_provider_attempts a WHERE a.org_id=f.org_id AND a.request_id=f.request_id)
  FROM freeze_idempotency f WHERE f.org_id=$1 AND f.project_id=$2 AND f.request_id=$3`,
			org, project, requestID).Scan(&reserveState, &reserved, &refund, &cancelled, &settled, &providerAttempts))
		require.Equal(t, "cancelled", reserveState)
		require.Positive(t, reserved)
		require.Equal(t, reserved, refund)
		require.EqualValues(t, 1, cancelled)
		require.Zero(t, settled)
		require.Zero(t, providerAttempts)
		var after, held int64
		require.NoError(t, pool.QueryRow(ctx, "SELECT balance_micros,frozen_micros FROM wallets WHERE org_id=$1", org).Scan(&after, &held))
		require.Equal(t, available, after)
		require.Zero(t, held)
	})
}

// The second transaction commits after dispatch has taken its initial reads,
// before the provider-attempt receipt insert and its authority recheck.
type kimiCompetingAttemptLedger struct {
	*billing.Billing
	before func(context.Context, int64) error
}

func (l *kimiCompetingAttemptLedger) BeginProviderAttemptOwnedTx(ctx context.Context, tx pgx.Tx, start billing.ProviderAttemptStart, owner string) (bool, error) {
	if l.before != nil {
		if start.RouteEvidence == nil || start.RouteEvidence.DeploymentID <= 0 {
			return false, fmt.Errorf("competing change requires a selected canonical deployment")
		}
		if err := l.before(ctx, start.RouteEvidence.DeploymentID); err != nil {
			return false, err
		}
	}
	return l.Billing.BeginProviderAttemptOwnedTx(ctx, tx, start, owner)
}

func kimiFixtureCompetingHealthWrite(ctx context.Context, pool *pgxpool.Pool, deploymentID int64) error {
	tag, err := pool.Exec(ctx, `UPDATE model_deployments SET updated_at=clock_timestamp()
		WHERE id=$1 AND admin_state='enabled' AND circuit_state='healthy'`, deploymentID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("expected one competing healthy deployment write")
	}
	return nil
}

func kimiFixtureCompetingFailedProbe(ctx context.Context, pool *pgxpool.Pool, deploymentID int64) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	operation := string(modeloperation.IDChatCompletions)
	// Native probe persistence locks exactly this operation before appending.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM model_deployment_operations
		WHERE deployment_id=$1 AND operation_id=$2 FOR UPDATE`, deploymentID, operation); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
INSERT INTO model_deployment_probes (
deployment_id,connection_id,operation_id,probe_profile_id,probe_profile_version,upstream_model,
reported_model,connection_revision,deployment_revision,credential_binding_id,credential_state_revision,
success,status_code,source_kind,source_ref,source_fingerprint,tested_at)
SELECT deployment_id,connection_id,operation_id,probe_profile_id,probe_profile_version,upstream_model,
reported_model,connection_revision,deployment_revision,credential_binding_id,credential_state_revision,
false,400,source_kind,source_ref||'-failed','sha256:'||repeat('e',64),clock_timestamp()
FROM model_deployment_probes WHERE deployment_id=$1 AND operation_id=$2 ORDER BY tested_at DESC,probe_id DESC LIMIT 1`,
		deploymentID, operation)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("expected one competing failed probe")
	}
	return tx.Commit(ctx)
}

func publishCurrentKimiFixtureDefinitions(t *testing.T, pool *pgxpool.Pool, migrations string) map[string]modelprofile.Definition {
	t.Helper()
	ctx := t.Context()
	ledger, err := schemaauthority.ExpectedLedger(migrations)
	require.NoError(t, err)
	authority := publication.AuthorityV2{Environment: "integration", ArtifactMigrationLedger: ledger,
		Publisher: publication.PublisherIdentityV2{Artifact: publication.ArtifactIdentity{Kind: "source", Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40), Version: "test", PublisherExecutableDigest: strings.Repeat("c", 64)}},
		ValidateBinding: func(b publication.DefinitionBindingV2, d modelprofile.Definition) error {
			_, err := qualification.BindDefinition(qualification.Binding{OperationID: b.OperationID, CapabilityID: b.CapabilityID, ExecutionProfileID: b.ExecutionProfileID,
				ExecutionProfileVersion: b.ExecutionProfileVersion, ProtocolProfileID: b.ProtocolProfileID, ProtocolProfileVersion: b.ProtocolProfileVersion,
				ProbeContractID: b.ProbeContractID, ProbeContractVersion: b.ProbeContractVersion, ExpectedProvider: b.ExpectedProvider,
				ExpectedUpstreamModel: b.ExpectedUpstreamModel, PublicPath: b.PublicPath}, d)
			return err
		},
	}
	publish := func(req publication.PlanRequestV2) {
		t.Helper()
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		require.NoError(t, err)
		plan, err := publication.BuildPlanV2(ctx, tx, authority, req)
		require.NoError(t, tx.Rollback(ctx))
		require.NoError(t, err)
		applied, err := publication.ApplyV2(ctx, pool, authority, req, plan)
		require.NoError(t, err)
		require.Equal(t, "committed", applied.Status)
	}
	publish(publication.PlanRequestV2{PublicationID: "kimi-text-legacy-import", Kind: "legacy_import"})
	definitions := make(map[string]modelprofile.Definition)
	for i, name := range []string{"kimi-k31-pro-chat-core", "qwen-beijing-hosted-chat", "qwen-hybrid-chat-core",
		"kimi-streamed-tools", "kimi-k3-cache-read-write", "glm-streamed-tools", "glm-53-flash-chat-core", "mimo-26-paygo-chat-tools",
		"minimax-m31-flash-paygo-chat-core", "bounded-inline-jpeg-chat", "kimi-qwen27b-bounded-inline-video"} {
		path := "capability-bundles/" + name + ".json"
		wire, err := os.ReadFile("../../" + path)
		require.NoError(t, err)
		bundle, err := publication.DecodeBundleV2(wire)
		require.NoError(t, err)
		authority.ApprovedBundleDigest = fmt.Sprintf("%x", sha256.Sum256(wire))
		authority.Publisher.Carrier = &publication.CarrierIdentityV2{Repository: "fixture/repository", Commit: strings.Repeat("f", 40), Tree: strings.Repeat("a", 40), Path: path, WorkflowRunID: int64(i + 1), ArtifactID: int64(i + 2)}
		publish(publication.PlanRequestV2{PublicationID: "kimi-text-" + name, Kind: "delta", BundleBytes: wire})
		for _, raw := range bundle.Definitions {
			d, err := modelprofile.DecodeDefinition(raw)
			require.NoError(t, err)
			if d.Profile().Provider == "kimi" || d.Profile().ID == "glm.5.3.api" {
				definitions[d.Profile().UpstreamModelIDs[0]] = d
			}
		}
	}
	return definitions
}

func activateCurrentTextFixtureRelease(t *testing.T, pool *pgxpool.Pool, h *Handler, actor, operator func(string, string, string) *http.Request, model, provider, origin string, definition modelprofile.Definition) runtimechange.DeploymentRelease {
	t.Helper()
	op := string(modeloperation.IDChatCompletions)
	mode := "base_relative"
	if provider == "kimi" {
		mode = "canonical_v1"
	}
	app := createCanonicalApplicationForTest(t, h, actor, canonicalModelApplicationCreateRequest{
		Connection: canonicalConnectionInput{Name: model + " China fixture", Provider: provider, BaseURL: origin,
			AdapterType: "openai_compatible", AdapterConfig: json.RawMessage(fmt.Sprintf(`{"endpoint_path_mode":%q}`, mode))},
		PublicModel: canonicalPublicModelInput{ModelName: model},
		Deployment:  canonicalDeploymentInput{UpstreamModel: model, ProfileDefinitionDigest: definition.Digest()},
		Credential:  canonicalCredentialInput{APIKey: "synthetic-kimi-text-upstream-key"},
		Operation:   canonicalOperationInput{OperationID: op},
	}, http.StatusCreated).Application
	bindingID := app.Credential.Bindings[0].ID
	type managementWire struct {
		Stage     string `json:"stage"`
		Path      string `json:"path"`
		OutputCap any    `json:"output_cap"`
		Stream    bool   `json:"stream"`
	}
	var managedRequests []managementWire
	stage := "operation"
	h.SetModelDeploymentProbeHTTPDoer(canonicalOperationProbeDoerFunc(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		require.Equal(t, origin+"/chat/completions", r.URL.String())
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, model, body["model"])
		require.Equal(t, http.MethodPost, r.Method)
		maxOutput := body["max_completion_tokens"]
		if maxOutput == nil {
			maxOutput = body["max_tokens"]
		}
		managedRequests = append(managedRequests, managementWire{stage, r.URL.Path, maxOutput, body["stream"] == true})
		if body["stream"] != true {
			return canonicalProbeHTTPResponse(200, fmt.Sprintf(`{"id":"fixture-op","created":1,"object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"OK","reasoning_content":"Check."},"finish_reason":"stop"}],"usage":{"prompt_tokens":309,"completion_tokens":101,"total_tokens":410}}`, model)), nil
		}
		if provider == "glm" {
			wire, err := os.ReadFile("../adapters/testdata/glm_stream_tools.sse")
			require.NoError(t, err)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(string(wire)))}, nil
		}
		return currentTextFixtureSSEResponse(model, "chatcmpl-fixture-probe", 309, 0, 256, 101, 71, body["tools"] != nil), nil
	}))
	probe := serveCanonicalOperationProbeForTest(t, h, actor, app.Deployment.ID, op, bindingID, "", http.StatusOK)
	require.True(t, probe.Success, model)
	var approvals []int64
	for _, capability := range []string{modelprofile.CapabilityReasoning, modelprofile.CapabilityStreaming} {
		stage = capability
		path := fmt.Sprintf("/api/v1/model-deployments/%d/operations/%s/capabilities/%s", app.Deployment.ID, op, capability)
		setPath := func(r *http.Request) {
			r.SetPathValue("deploymentID", strconv.FormatInt(app.Deployment.ID, 10))
			r.SetPathValue("operationID", op)
			r.SetPathValue("capabilityID", capability)
		}
		request := actor(http.MethodPost, path+"/probes", fmt.Sprintf(`{"credential_binding_id":%d}`, bindingID))
		setPath(request)
		result := httptest.NewRecorder()
		h.ProbeCanonicalModelCapability(result, request)
		require.Equal(t, http.StatusOK, result.Code, result.Body.String())
		var qualification modelCapabilityProbeResult
		require.NoError(t, json.Unmarshal(result.Body.Bytes(), &qualification))
		require.True(t, qualification.Success, result.Body.String())
		request = operator(http.MethodPost, path+"/routing-approvals", fmt.Sprintf(`{"capability_probe_id":%d,"reason":"approve exact synthetic scenario"}`, qualification.CapabilityProbeID))
		setPath(request)
		result = httptest.NewRecorder()
		h.ApproveCanonicalModelCapabilityRouting(result, request)
		require.Equal(t, http.StatusCreated, result.Code, result.Body.String())
		var approved modelCapabilityApprovalResult
		require.NoError(t, json.Unmarshal(result.Body.Bytes(), &approved))
		approvals = append(approvals, approved.ApprovalID)
	}
	receipt, _ := serveCanonicalDeploymentReleaseAuthoring(t, h, actor, canonicalDeploymentReleaseAuthoringRequest{
		PublicModelID: app.PublicModel.ID, Baseline: runtimechange.DeploymentReleaseBaseline{Kind: runtimechange.DeploymentReleaseBaselineInitial},
		Selections:              []runtimechange.DeploymentReleaseSelection{{DeploymentID: app.Deployment.ID, OperationID: op}},
		ProfileDefinitionDigest: definition.Digest(), PublicContextLimit: 16384, PublicOutputLimit: 1024,
		CapabilityApprovalIDs: approvals, Reason: "publish exact Kimi text charging scenario",
	}, "kimi-text-author-"+model, http.StatusCreated)
	release := receipt.Release
	_, _ = serveCanonicalLifecycleMutation(t, h, actor, release.ReleaseRef, "activate-initial", fmt.Sprintf(`{"expected_release_version":%d,"reason":"activate ordinary billing fixture"}`, release.Version), "kimi-text-activate-"+model, h.ActivateInitialCanonicalDeploymentLifecycle, http.StatusOK)
	require.Len(t, managedRequests, 3)
	wire, err := json.Marshal(managedRequests)
	require.NoError(t, err)
	writeCurrentTextFixtureEvidence(t, model+"-management-wire.json", wire)
	return release
}

func applyCurrentTextFixturePrices(t *testing.T, h *Handler, pool *pgxpool.Pool, org, project, author, approver int64, models []string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/enterprise-finance/customer-price-tables", h.CreateCustomerPriceTable)
	mux.HandleFunc("POST /api/v1/enterprise-finance/customer-price-tables/{table_ref}/{version}/approve", h.ApproveCustomerPriceTable)
	mux.HandleFunc("POST /api/v1/enterprise-finance/customer-price-bindings", h.BindCustomerPriceTable)
	prices := middleware.AdminAuth(pool, localTextJWT)(middleware.CustomerContext(pool)(middleware.RequireOrganizationRoles(auth.RolePlatformAdmin, auth.RoleBillingAdmin)(mux)))
	apply := func(id int64, route, body string, status int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/enterprise-finance/"+route, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+testutil.MustAdminSessionJWT(t, t.Context(), pool, id, org, auth.RoleBillingAdmin, localTextJWT))
		w := httptest.NewRecorder()
		prices.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
	}
	const components = `[{"meter":"input_tokens","unit_quantity":"1000000","amount":{"value_minor":"2000000","scale":1000000,"currency":"CNY"}},{"meter":"output_tokens","unit_quantity":"1000000","amount":{"value_minor":"4000000","scale":1000000,"currency":"CNY"}},{"meter":"cache_read_tokens","unit_quantity":"1000000","amount":{"value_minor":"1000000","scale":1000000,"currency":"CNY"}},{"meter":"cache_creation_tokens","unit_quantity":"1000000","amount":{"value_minor":"3000000","scale":1000000,"currency":"CNY"}}]`
	entries := make([]string, 0, len(models))
	for _, model := range models {
		entries = append(entries, fmt.Sprintf(`{"public_model":%q,"operation":%q,"components":%s}`, model, modeloperation.IDChatCompletions, components))
	}
	wire := fmt.Sprintf(`{"org_id":%d,"table_ref":"kimi-text-regular","version":1,"effective_from":%q,"entries":[%s]}`, org, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), strings.Join(entries, ","))
	apply(author, "customer-price-tables", wire, http.StatusCreated)
	approve := fmt.Sprintf(`{"org_id":%d}`, org)
	apply(author, "customer-price-tables/kimi-text-regular/1/approve", approve, http.StatusConflict)
	apply(approver, "customer-price-tables/kimi-text-regular/1/approve", approve, http.StatusNoContent)
	apply(approver, "customer-price-bindings", fmt.Sprintf(`{"org_id":%d,"project_id":%d,"table_ref":"kimi-text-regular","table_version":1,"expected_revision":0}`, org, project), http.StatusCreated)
}

func createCurrentTextFixtureFeed(t *testing.T, h *Handler, pool *pgxpool.Pool, org, project, actor int64, feed *completedfeed.Service) func(string) []byte {
	t.Helper()
	prefix := fmt.Sprintf("/api/v1/data-exchange/xinsight/connections/%d", project)
	control := func(path, body string, handler http.HandlerFunc, wanted int) *httptest.ResponseRecorder {
		t.Helper()
		r := apiKeyIntegrationRequest(t, pool, http.MethodPost, prefix+path, body, actor, org, auth.RolePlatformAdmin, "kimi-text-feed-"+path)
		r.SetPathValue("project_id", strconv.FormatInt(project, 10))
		w := httptest.NewRecorder()
		handler(w, r)
		require.Equal(t, wanted, w.Code, w.Body.String())
		return w
	}
	const label = "kimi-text-project-feed"
	created := control("/credentials", xInsightFeedCreateBody(t, label, "127.0.0.1/32"), h.CreateXInsightFeedCredential, http.StatusCreated)
	var credential struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &credential))
	require.Positive(t, credential.ID)
	_, token := testXInsightFeedRegistration(t, label)
	control("/credentials/activate", fmt.Sprintf(`{"staged_credential_id":%d}`, credential.ID), h.ActivateInitialXInsightFeedCredential, http.StatusOK)
	control("/resume", "", h.ResumeXInsightFeedConnection, http.StatusOK)
	resolver, err := middleware.NewClientIPResolver(nil)
	require.NoError(t, err)
	read := middleware.CompletedExecutionFeedAuth(pool, localTextKeyHash, resolver)(feed.Handler())
	return func(cursor string) []byte {
		t.Helper()
		path := "/api/v1/integrations/xinsight/completed-executions"
		if cursor != "" {
			path += "?cursor=" + url.QueryEscape(cursor)
		}
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		read.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w.Body.Bytes()
	}
}

func currentTextFixtureSSEResponse(model, id string, input, hit, write, output, reasoning int64, tool bool) *http.Response {
	var details string
	if strings.HasPrefix(model, "kimi-") {
		details = fmt.Sprintf(`,"prompt_tokens_details":{"cached_tokens":%d,"cache_write_tokens":%d}`, hit, write)
	} else {
		details = fmt.Sprintf(`,"prompt_tokens_details":{"cached_tokens":%d}`, hit)
	}
	part := func(choices string) string {
		return fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1,"model":%q,"choices":%s}`, id, model, choices)
	}
	first := part(`[{"index":0,"delta":{"role":"assistant","reasoning_content":"Check."},"finish_reason":null}]`)
	second := part(`[{"index":0,"delta":{"content":"OK"},"finish_reason":null}]`)
	finish := part(`[{"index":0,"delta":{},"finish_reason":"stop"}]`)
	if tool {
		second = part(`[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_echo","type":"function","function":{"name":"unirouter_probe_echo","arguments":"{\"value\":\"UNIROUTER_TOOL_PROBE_OK\"}"}}]},"finish_reason":null}]`)
		finish = part(`[{"index":0,"delta":{},"finish_reason":"tool_calls"}]`)
	}
	usage := strings.TrimSuffix(part("[]"), "}") + fmt.Sprintf(`,"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d,"completion_tokens_details":{"reasoning_tokens":%d}%s}}`, input, output, input+output, reasoning, details)
	body := "data: " + strings.Join([]string{first, second, finish, usage, "[DONE]"}, "\n\ndata: ") + "\n\n"
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func readCurrentTextFixtureViewer(t *testing.T, h *Handler, pool *pgxpool.Pool, org, project, viewer, outsider, logID int64, requestID string, amount int64) []byte {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/logs", h.ListLogs)
	mux.HandleFunc("GET /api/v1/logs/{id}", h.GetLogDetail)
	entry := middleware.AdminAuth(pool, localTextJWT)(middleware.CustomerContext(pool)(mux))
	get := func(token, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		entry.ServeHTTP(w, r)
		return w
	}
	token := testutil.MustAdminSessionJWT(t, t.Context(), pool, viewer, org, auth.RoleViewer, localTextJWT)
	foreignToken := testutil.MustAdminSessionJWT(t, t.Context(), pool, outsider, org, auth.RoleMember, localTextJWT)
	list := get(token, fmt.Sprintf("/api/v1/logs?request_id=%s&project_id=%d", requestID, project))
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	require.Contains(t, list.Body.String(), requestID)
	path := fmt.Sprintf("/api/v1/logs/%d", logID)
	detail := get(token, path)
	require.Equal(t, http.StatusOK, detail.Code, detail.Body.String())
	unauthorized := get(foreignToken, path)
	require.Equal(t, http.StatusNotFound, unauthorized.Code, unauthorized.Body.String())
	var read struct {
		Project int64  `json:"project_id"`
		Request string `json:"request_id"`
		Charged string `json:"cost_micros"`
	}
	require.NoError(t, json.Unmarshal(detail.Body.Bytes(), &read))
	require.Equal(t, project, read.Project)
	require.Equal(t, requestID, read.Request)
	require.Equal(t, strconv.FormatInt(amount, 10), read.Charged)
	wire, err := json.MarshalIndent(map[string]any{"org_id": org, "project_id": project, "role": "project_viewer", "mode": "authenticated_handler",
		"request_id": requestID, "list_status": list.Code, "detail_status": detail.Code, "outsider_detail_status": unauthorized.Code,
		"charged_cost_micros": read.Charged}, "", "  ")
	require.NoError(t, err)
	return wire
}

func writeCurrentTextFixtureEvidence(t *testing.T, name string, wire []byte) {
	t.Helper()
	if dir := os.Getenv("KIMI_TEXT_FIXTURE_EVIDENCE_DIR"); dir != "" {
		require.NoError(t, os.MkdirAll(dir, 0700))
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		require.NoError(t, err, "use an empty evidence directory for each run")
		_, err = file.Write(wire)
		require.NoError(t, err)
		require.NoError(t, file.Close())
	}
}

type localTextViewerCase struct {
	RequestID  string `json:"requestId"`
	Model      string `json:"model"`
	CostMicros string `json:"costMicros"`
}

func verifyCurrentTextFixtureBrowser(t *testing.T, h *Handler, pool *pgxpool.Pool, org, project, author, viewer int64, cases []localTextViewerCase) {
	t.Helper()
	script := os.Getenv("KIMI_TEXT_FIXTURE_BROWSER")
	if script == "" {
		return
	}
	ctx := t.Context()
	const password = "Synthetic-local-member-94!"
	digest, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE users SET password_hash=$2 WHERE id=$1`, viewer, string(digest))
	require.NoError(t, err)
	mux := http.NewServeMux()
	member := func(handler http.HandlerFunc) http.Handler {
		return middleware.AdminAuth(pool, localTextJWT)(middleware.CustomerContext(pool)(handler))
	}
	mux.HandleFunc("POST /api/v1/auth/login", h.Login)
	mux.HandleFunc("GET /api/v1/auth/oidc/config", h.OIDCConfig)
	mux.Handle("GET /api/v1/me", member(h.GetMe))
	mux.Handle("GET /api/v1/projects", member(h.ListProjects))
	mux.Handle("GET /api/v1/keys", member(h.ListAPIKeys))
	mux.Handle("GET /api/v1/model-catalog", member(h.ListApprovedModelCatalog))
	mux.Handle("GET /api/v1/usage/analytics", member(h.UsageAnalytics))
	mux.Handle("GET /api/v1/logs", member(h.ListLogs))
	mux.Handle("GET /api/v1/logs/{id}", member(h.GetLogDetail))
	front := os.Getenv("KIMI_TEXT_FIXTURE_DIST")
	mux.Handle("GET /assets/", http.FileServer(http.Dir(front)))
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(front, "index.html"))
	}))
	server := httptest.NewServer(mux)
	defer server.Close()
	browserCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	command := exec.CommandContext(browserCtx, os.Getenv("KIMI_TEXT_FIXTURE_NODE"), script, "viewer", os.Getenv("KIMI_TEXT_FIXTURE_CHROMIUM"))
	in, err := command.StdinPipe()
	require.NoError(t, err)
	defer in.Close()
	out, err := command.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, command.Start())
	defer func() {
		if command.ProcessState == nil {
			cancel()
			_ = command.Wait()
		}
	}()
	frame := map[string]any{"origin": server.URL, "username": "kimi-text-project-viewer", "password": password,
		"orgId": org, "projectId": project, "projectSlug": "kimi-text", "chats": cases}
	require.NoError(t, json.NewEncoder(in).Encode(frame))
	reader := bufio.NewScanner(out)
	var receipts []json.RawMessage
	type viewerEvent struct {
		Phase string `json:"phase"`
		Me    int    `json:"sameSessionMe"`
		Login int    `json:"loginHttp"`
		Chats []struct {
			RequestID string `json:"requestId"`
			Model     string `json:"model"`
			Charge    struct {
				DetailMicros string `json:"detailMicros"`
				Matches      bool   `json:"matches"`
			} `json:"charge"`
		} `json:"chats"`
	}
	readPhase := func(wanted string) viewerEvent {
		t.Helper()
		var event viewerEvent
		require.True(t, reader.Scan(), reader.Err())
		require.NoError(t, json.Unmarshal(reader.Bytes(), &event))
		require.Equal(t, wanted, event.Phase, reader.Text())
		receipts = append(receipts, append(json.RawMessage(nil), reader.Bytes()...))
		return event
	}
	before := readPhase("before")
	require.Equal(t, http.StatusOK, before.Login)
	require.Equal(t, http.StatusOK, before.Me)
	require.Len(t, before.Chats, len(cases))
	for i, row := range before.Chats {
		require.Equal(t, cases[i], localTextViewerCase{RequestID: row.RequestID, Model: row.Model, CostMicros: row.Charge.DetailMicros})
		require.True(t, row.Charge.Matches)
	}
	adminMux := http.NewServeMux()
	adminMux.HandleFunc("DELETE /api/v1/projects/{id}/members/{user_id}", h.DeleteProjectMember)
	adminMux.HandleFunc("DELETE /api/v1/users/{id}", h.DeleteUser)
	admin := middleware.AdminAuth(pool, localTextJWT)(middleware.CustomerContext(pool)(middleware.RequireOrganizationRoles(auth.RoleOrgAdmin)(adminMux)))
	token := testutil.MustAdminSessionJWT(t, ctx, pool, author, org, auth.RoleOrgAdmin, localTextJWT)
	remove := func(path string) {
		r := httptest.NewRequest(http.MethodDelete, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		admin.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	remove(fmt.Sprintf("/api/v1/projects/%d/members/%d", project, viewer))
	_, err = io.WriteString(in, "unbind\n")
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, readPhase("after_unbind").Me)
	remove(fmt.Sprintf("/api/v1/users/%d", viewer))
	_, err = io.WriteString(in, "disable\n")
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, readPhase("after_disable").Me)
	require.NoError(t, in.Close())
	require.False(t, reader.Scan(), reader.Text())
	require.NoError(t, reader.Err())
	require.NoError(t, command.Wait())
	wire, err := json.MarshalIndent(receipts, "", "  ")
	require.NoError(t, err)
	writeCurrentTextFixtureEvidence(t, "project-viewer-browser.json", wire)
	revocations := map[string]int{}
	for action, id := range map[string]string{"project.member.remove": fmt.Sprintf("%d:%d", project, viewer), "user.offboard": fmt.Sprint(viewer)} {
		var count int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE org_id=$1 AND user_id=$2 AND action=$3 AND resource_id=$4`, org, author, action, id).Scan(&count))
		require.Equal(t, 1, count)
		revocations[action] = count
	}
	audit, err := json.Marshal(revocations)
	require.NoError(t, err)
	writeCurrentTextFixtureEvidence(t, "project-viewer-revocation-audit.json", audit)
}

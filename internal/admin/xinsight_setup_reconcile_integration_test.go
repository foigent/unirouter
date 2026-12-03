//go:build integration

package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/uniroute/unirouter/internal/auth"
	"github.com/uniroute/unirouter/internal/customercontext"
	"github.com/uniroute/unirouter/internal/migrate"
	"github.com/uniroute/unirouter/internal/runtimegeneration"
	"github.com/uniroute/unirouter/internal/schemaauthority"
	"github.com/uniroute/unirouter/internal/sourcefacts"
	"github.com/uniroute/unirouter/internal/testutil"
	"github.com/uniroute/unirouter/internal/xinsightconnector"
)

// Opt-in seed for the existing disposable Linux installer acceptance. It uses
// the same native consent/redeem/control/ack fixture as the isolated PG test,
// against the installer's exact, independently bound M127 synthetic database.
// Ordinary integration runs skip this; no schema install/reset/cleanup occurs.
func TestCommunityInstallerSeedPairedM127Integration(t *testing.T) {
	if os.Getenv("UR_COMMUNITY_INSTALLER_SEED") != "paired-m127" {
		t.Skip("only the disposable community installer explicitly seeds this fixture")
	}
	require.Equal(t, "linux", runtime.GOOS)
	require.Equal(t, "true", os.Getenv("GITHUB_ACTIONS"))
	var expected struct {
		SystemIdentifier string `json:"system_identifier"`
		Database         string `json:"database"`
		DatabaseOID      int64  `json:"database_oid"`
		Owner            string `json:"owner"`
		Role             string `json:"role"`
	}
	require.NoError(t, json.Unmarshal([]byte(os.Getenv("UR_COMMUNITY_INSTALLER_SEED_TARGET")), &expected))
	require.NotEmpty(t, expected.SystemIdentifier)
	require.Positive(t, expected.DatabaseOID)
	require.Equal(t, "uniroute", expected.Database)
	pool, err := pgxpool.New(t.Context(), os.Getenv("TEST_DATABASE_URL"))
	require.NoError(t, err)
	defer pool.Close()
	var system, database, role, ceiling string
	var oid int64
	require.NoError(t, pool.QueryRow(t.Context(), `SELECT (SELECT system_identifier::text FROM pg_control_system()),current_database(),
(SELECT oid::bigint FROM pg_database WHERE datname=current_database()),current_user,(SELECT max(version) FROM schema_migrations)`).Scan(&system, &database, &oid, &role, &ceiling))
	require.Equal(t, expected.SystemIdentifier, system)
	require.Equal(t, expected.Database, database)
	require.Equal(t, expected.DatabaseOID, oid)
	require.Equal(t, expected.Owner, role)
	require.Equal(t, expected.Role, role)
	expectedSchema := os.Getenv("UR_COMMUNITY_INSTALLER_SEED_SCHEMA")
	require.Contains(t, []string{schemaauthority.XInsightCommunicationHead, schemaauthority.UpstreamReleaseObservationHead}, expectedSchema)
	require.Equal(t, expectedSchema, ceiling)
	f := sourceControlFixture{xInsightFeedAuthorizationFixture: newXInsightFeedAuthorizationFixtureWithPool(t, false, pool)}
	f.source, err = sourcefacts.New(pool, sourcefacts.Options{Enabled: true, ContentEnabled: true, SourceInstance: "synthetic-source-control", CursorSecret: syntheticSourceControlSecret})
	require.NoError(t, err)
	require.NoError(t, f.source.CheckReady(t.Context()))
	f.handler = NewHandler(pool, syntheticSourceControlSecret, []byte("0123456789abcdef01234567"), nil)
	f.handler.SetSourceFactsController(f.source)
	pairNormalSetup(t, newNormalSetupFixtureFromSource(t, f))
}

// The supported real predecessor includes a native paired setup, an eligible
// session and a live session. Exercise actual business callbacks through the
// production startup owner; no Provider or external XI participates.
func TestBackgroundStartupProtectsPairedUpgradeAndReleasesActualWritersIntegration(t *testing.T) {
	pool := testutil.SetupMigratedThroughTestDB(t, schemaauthority.XInsightCommunicationHead)
	// Model the installer's already populated ordinary customer, then add the
	// exact same native seed fixture. Its extra standard org must not replace
	// or mutate the explicit customer. Leave one real baseline membership due.
	var ordinaryOrg, ordinaryUser, ordinaryProject int64
	require.NoError(t, pool.QueryRow(t.Context(), `INSERT INTO orgs(name,status,org_type) VALUES('synthetic ordinary customer','active','customer') RETURNING id`).Scan(&ordinaryOrg))
	require.NoError(t, pool.QueryRow(t.Context(), `INSERT INTO users(org_id,username,password_hash,role,organization_role,status)
VALUES($1,'synthetic-ordinary-admin','synthetic-unusable-hash','org_admin','org_admin','active') RETURNING id`, ordinaryOrg).Scan(&ordinaryUser))
	require.NoError(t, pool.QueryRow(t.Context(), `INSERT INTO projects(org_id,name,slug,status,budget_period)
VALUES($1,'Ordinary default','default','active','none') RETURNING id`, ordinaryOrg).Scan(&ordinaryProject))
	body := filepath.Join(t.TempDir(), "synthetic-protected-body")
	raw := []byte("Synthetic paired upgrade body; no customer or Provider data.\n")
	require.NoError(t, os.WriteFile(body, raw, 0600))
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	// Match the real installer's nonempty retained history before pairing.
	// Producer identity and the independently bound storage identity differ.
	_, err := pool.Exec(t.Context(), `INSERT INTO wallets(org_id,balance_micros) VALUES($1,1234567);
INSERT INTO transactions(request_id,org_id,project_id,type,status,amount_micros,balance_after_micros,note)
VALUES('synthetic-linux-history',$1,$2,'topup','completed',1234567,1234567,'Synthetic preservation fixture');
INSERT INTO execution_content_streams(org_id,project_id,source_instance) VALUES($1,$2,'synthetic-source-control');
INSERT INTO execution_content_objects(content_ref,org_id,project_id,source_fact_id,revision,storage_identity,
storage_binding_token,policy_version,policy_config,policy_effective_at,recovery_epoch,relative_path,state,
reserved_bytes,saved_bytes,digest,expires_at,lease_owner,lease_expires_at)
VALUES('uc1_'||$3,$1,$2,'synthetic-linux-history',1,'community-linux-history',$4,1,
convert_to('{}','UTF8'),clock_timestamp(),1,$3,'ready',0,$5,'sha256:'||$3,
clock_timestamp()+interval '1 day','synthetic-linux-history',clock_timestamp());`,
		pgx.QueryExecModeSimpleProtocol, ordinaryOrg, ordinaryProject, digest, strings.Repeat("a", 64), len(raw))
	require.NoError(t, err)
	ordinaryRows := func() string {
		var row string
		require.NoError(t, pool.QueryRow(t.Context(), `SELECT jsonb_build_object('org',(SELECT to_jsonb(o) FROM orgs o WHERE id=$1),
'users',(SELECT jsonb_agg(to_jsonb(u) ORDER BY id) FROM users u WHERE org_id=$1),
'projects',(SELECT jsonb_agg(to_jsonb(p) ORDER BY id) FROM projects p WHERE org_id=$1),
'wallet',(SELECT to_jsonb(w) FROM wallets w WHERE org_id=$1),
'transactions',(SELECT jsonb_agg(to_jsonb(x) ORDER BY id) FROM transactions x WHERE org_id=$1),
'content_streams',(SELECT jsonb_agg(to_jsonb(s) ORDER BY project_id) FROM execution_content_streams s WHERE org_id=$1),
'content_objects',(SELECT jsonb_agg(to_jsonb(o) ORDER BY content_ref) FROM execution_content_objects o WHERE org_id=$1))::text`, ordinaryOrg).Scan(&row))
		return row
	}
	ordinaryBefore := ordinaryRows()
	wrongProducer, err := sourcefacts.New(pool, sourcefacts.Options{Enabled: true, ContentEnabled: true,
		SourceInstance: "community-linux-history", CursorSecret: syntheticSourceControlSecret})
	require.NoError(t, err)
	require.EqualError(t, wrongProducer.CheckReady(t.Context()), "content producer instance changed")
	require.Equal(t, ordinaryBefore, ordinaryRows(), "readiness refusal cannot rebind protected history")
	source := sourceControlFixture{xInsightFeedAuthorizationFixture: newXInsightFeedAuthorizationFixtureWithPool(t, false, pool)}
	source.source, err = sourcefacts.New(pool, sourcefacts.Options{Enabled: true, ContentEnabled: true, SourceInstance: "synthetic-source-control", CursorSecret: syntheticSourceControlSecret})
	require.NoError(t, err)
	require.NoError(t, source.source.CheckReady(t.Context()))
	source.handler = NewHandler(pool, syntheticSourceControlSecret, []byte("0123456789abcdef01234567"), nil)
	source.handler.SetSourceFactsController(source.source)
	f := newNormalSetupFixtureFromSource(t, source)
	pairNormalSetup(t, f)
	require.Equal(t, ordinaryBefore, ordinaryRows(), "native paired seed preserves the populated ordinary customer")
	_, err = f.pool.Exec(t.Context(), `UPDATE xinsight_connector_installations SET setup_state='provisioning' WHERE installation_id=$1`, cp2bInstallationID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `INSERT INTO admin_sessions(user_id,sid_hash,issued_at,expires_at)
VALUES($1,decode(repeat('81',32),'hex'),now()-interval '2 hours',now()-interval '1 hour'),
($1,decode(repeat('82',32),'hex'),now()-interval '1 hour',now()+interval '1 hour')`, f.actorID)
	require.NoError(t, err)
	beforeMigration := normalSetupOriginalTables(t, f)
	require.NoError(t, migrate.RunExisting(t.Context(), f.pool, testutil.MigrationsDir(t)))
	requireNormalSetupRowsPreservedAcrossCurrentUpgrade(t, f, beforeMigration)
	ledger, err := schemaauthority.ExpectedLedger(testutil.MigrationsDir(t))
	require.NoError(t, err)
	id := runtimegeneration.Identity{Instance: "uri_" + strings.Repeat("8", 32), Artifact: "sha256:" + strings.Repeat("8", 64)}
	_, _, err = runtimegeneration.Renew(t.Context(), f.pool, id, runtimegeneration.CurrentManifest(schemaauthority.SupportedSchemaHeads()), ledger, false)
	require.NoError(t, err)
	newPlan := func(name, previous, expected string, members []runtimegeneration.Identity) runtimegeneration.IngressPlan {
		wire := []byte(name)
		return runtimegeneration.IngressPlan{ChangeID: name, PredecessorID: previous, ExpectedConfigDigest: expected,
			DesiredConfigBytes: wire, DesiredConfigDigest: fmt.Sprintf("%x", sha256.Sum256(wire)), Before: []runtimegeneration.Identity{}, After: members}
	}
	empty := newPlan("synthetic-maintenance", "", strings.Repeat("0", 64), []runtimegeneration.Identity{})
	_, err = runtimegeneration.PrepareIngress(t.Context(), f.pool, empty)
	require.NoError(t, err)
	_, err = runtimegeneration.CompleteIngress(t.Context(), f.pool, empty.ChangeID, empty.DesiredConfigDigest, true, json.RawMessage(`{"synthetic":true}`))
	require.NoError(t, err)
	customer, err := customercontext.Resolve(t.Context(), f.pool)
	require.NoError(t, err)
	require.True(t, customer.Ready())
	require.Equal(t, ordinaryOrg, customer.OrganizationID, "paired standard org cannot take over ordinary customer identity")
	protected := func() map[string]string {
		v := normalSetupOriginalTables(t, f)
		// Only the existing native-control projections change in this test.
		delete(v, "runtime_generations")
		delete(v, "runtime_support_manifests")
		delete(v, "runtime_ingress_changes")
		return v
	}
	before := protected()
	startup := runtimegeneration.NewBackgroundStartup()
	defer startup.Stop()
	var baselineCalls atomic.Int32
	cleanupError, setupError := make(chan error, 1), make(chan error, 1)
	cleanupDone := startup.Go(t.Context(), func(ctx context.Context) { cleanupError <- f.handler.CleanupOldData(ctx, 30) })
	setupDone := startup.Go(t.Context(), func(ctx context.Context) { setupError <- f.handler.AdvanceXInsightSetups(ctx, 32) })
	startup.Start(func(ctx context.Context) error {
		baselineCalls.Add(1)
		_, err := customercontext.EnsureResolvedBaseline(ctx, f.pool, customer)
		return err
	})
	observe := func(want bool) {
		t.Helper()
		allowed, err := runtimegeneration.BackgroundStartAllowed(t.Context(), f.pool, id, ledger)
		require.NoError(t, err)
		require.Equal(t, want, allowed)
		if allowed {
			startup.Admit()
		}
	}
	observe(false)
	require.Zero(t, baselineCalls.Load())
	require.False(t, startup.Ready())
	require.Equal(t, before, protected(), "actual cleanup/setup/baseline remain silent while held")
	// A legitimate setup transition is waiting, rather than being hidden by
	// timestamp exceptions. Unrelated/progress mutations still change hashes.
	tx, err := f.pool.Begin(t.Context())
	require.NoError(t, err)
	var original, changed string
	require.NoError(t, tx.QueryRow(t.Context(), `SELECT to_jsonb(t)::text FROM xinsight_connector_installations t WHERE installation_id=$1`, cp2bInstallationID).Scan(&original))
	_, err = tx.Exec(t.Context(), `UPDATE xinsight_connector_installations SET setup_progress='{"unexpected":true}' WHERE installation_id=$1`, cp2bInstallationID)
	require.NoError(t, err)
	require.NoError(t, tx.QueryRow(t.Context(), `SELECT to_jsonb(t)::text FROM xinsight_connector_installations t WHERE installation_id=$1`, cp2bInstallationID).Scan(&changed))
	require.NotEqual(t, original, changed, "full protected rows detect changes outside startup")
	require.NoError(t, tx.Rollback(t.Context()))
	join := newPlan("synthetic-admit", empty.ChangeID, empty.DesiredConfigDigest, []runtimegeneration.Identity{id})
	_, err = runtimegeneration.PrepareIngress(t.Context(), f.pool, join)
	require.NoError(t, err)
	observe(false)
	require.Equal(t, before, protected(), "pending_join is not applied admission")
	_, err = runtimegeneration.CompleteIngress(t.Context(), f.pool, join.ChangeID, join.DesiredConfigDigest, true, json.RawMessage(`{"synthetic":true}`))
	require.NoError(t, err)
	observe(true)
	select {
	case <-startup.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("actual deferred baseline did not finish")
	}
	require.NoError(t, startup.Err())
	<-cleanupDone
	<-setupDone
	require.NoError(t, <-cleanupError)
	require.NoError(t, <-setupError)
	observe(true)
	require.Equal(t, int32(1), baselineCalls.Load())
	require.True(t, startup.Ready())
	var membership int
	require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM project_members WHERE project_id=$1 AND user_id=$2 AND role='project_admin'`, ordinaryProject, ordinaryUser).Scan(&membership))
	require.Equal(t, 1, membership, "the deferred real baseline mutator runs only after admission")
	var expired, live int
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT count(*) FILTER(WHERE expires_at<clock_timestamp()),count(*) FILTER(WHERE sid_hash=decode(repeat('82',32),'hex')) FROM admin_sessions`).Scan(&expired, &live))
	require.Zero(t, expired)
	require.Equal(t, 1, live)
	var state string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT setup_state FROM xinsight_connector_installations WHERE installation_id=$1`, cp2bInstallationID).Scan(&state))
	require.Equal(t, "waiting_data", state)
	currentBody, err := os.ReadFile(body)
	require.NoError(t, err)
	require.Equal(t, raw, currentBody)
	require.Equal(t, ordinaryBefore, ordinaryRows(), "released native writers preserve retained customer, money and content history")
	require.NotEqual(t, before, protected(), "legitimate writes resume after admission")
}

// Build the real supported predecessor, rather than downgrading a current
// fixture or inserting a fabricated completed setup row.
func normalSetupM127Fixture(t *testing.T) normalSetupFixture {
	t.Helper()
	pool := testutil.SetupMigratedThroughTestDB(t, schemaauthority.XInsightCommunicationHead)
	f := sourceControlFixture{xInsightFeedAuthorizationFixture: newXInsightFeedAuthorizationFixtureWithPool(t, false, pool)}
	var err error
	f.source, err = sourcefacts.New(pool, sourcefacts.Options{Enabled: true, ContentEnabled: true, SourceInstance: "synthetic-source-control", CursorSecret: syntheticSourceControlSecret})
	require.NoError(t, err)
	require.NoError(t, f.source.CheckReady(t.Context()))
	f.handler = NewHandler(pool, syntheticSourceControlSecret, []byte("0123456789abcdef01234567"), nil)
	f.handler.SetSourceFactsController(f.source)
	return newNormalSetupFixtureFromSource(t, f)
}

// Use the actual consent and native redeem journal. The peer response is a
// synthetic fixture; no external XI or production credential participates.
func pairNormalSetup(t *testing.T, f normalSetupFixture) {
	t.Helper()
	put := f.put(f.preview(t))
	w := f.human(t, "reconcile-consent", put, f.handler.CreateXInsightSetup)
	require.Equal(t, 202, w.Code, w.Body.String())
	prepared, err := f.journal.PrepareRedeem(t.Context(), cp2bInstallationID)
	require.NoError(t, err)
	operation := cp2bPrepareOperation()
	operation.ProjectID = prepared.ControlProjectID
	wire, err := operation.CanonicalJSON()
	require.NoError(t, err)
	installation, err := json.Marshal(map[string]any{
		"installation_id": cp2bInstallationID, "deployment_id": cp2bDeploymentID,
		"project_id": prepared.ControlProjectID, "final_event_scope": operation.EventScope,
	})
	require.NoError(t, err)
	result, err := json.Marshal(map[string]json.RawMessage{"installation": installation, "operation": wire})
	require.NoError(t, err)
	require.NoError(t, f.journal.FinalizeRedeemFromOrigin(t.Context(), prepared, result, f.peer.URL))
	executor, err := NewXInsightConnectorActivationExecutor(f.handler, cp2bBindingResolver{})
	require.NoError(t, err)
	counterpart := &cp2bCounterpart{}
	agent, err := xinsightconnector.NewTransactionalAgent(cp2bInstallationID, counterpart, f.journal, executor)
	require.NoError(t, err)
	runV2 := func(o xinsightconnector.ControlOperationV2) xinsightconnector.ControlResultV2 {
		counterpart.operation = canonicalCP2BOperation(t, o)
		processed, e := agent.RunOnce(t.Context())
		require.NoError(t, e)
		require.True(t, processed)
		return decodeCP2BResult(t, counterpart.acks[len(counterpart.acks)-1])
	}
	preparedResult := runV2(operation)
	priorSHA, err := preparedResult.CanonicalSHA256()
	require.NoError(t, err)
	registration := cp2bReceiverRegistration(t, auth.ReceiverFeedTokenPrefix+strings.Repeat("ab", 32))
	register := cp2bRegisterOperation(operation, priorSHA, registration)
	register.ProjectID = prepared.ControlProjectID
	registerRequest := register.Request.(xinsightconnector.RegisterReceiverRequestV2)
	registerRequest.SourceInstance = f.source.SourceInstance()
	register.Request = registerRequest
	registered := runV2(register)
	priorSHA, err = registered.CanonicalSHA256()
	require.NoError(t, err)
	resume := cp2bResumeOperation(t, register, registered, priorSHA)
	resume.ProjectID = prepared.ControlProjectID
	resumeRequest := resume.Request.(xinsightconnector.ResumeSourceRequestV2)
	resumeRequest.SourceInstance = f.source.SourceInstance()
	resume.Request = resumeRequest
	resumed := runV2(resume)
	priorSHA, err = resumed.CanonicalSHA256()
	require.NoError(t, err)
	var sourceBinding string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT source_binding_sha256 FROM xinsight_connector_installations WHERE installation_id=$1`, cp2bInstallationID).Scan(&sourceBinding))
	for _, name := range []string{"05-policy-pair-operation", "07-source-enroll-pair-operation"} {
		o := loadAdminV3(t, name)
		if name == "05-policy-pair-operation" {
			o.OperationID = "xco_EEEEEEEEEEEEEEEEEEEEEE"
		} else {
			o.OperationID = "xco_FFFFFFFFFFFFFFFFFFFFFF"
		}
		o.ProjectID = prepared.ControlProjectID
		o.PredecessorOperationID, o.PredecessorResultSHA256 = resume.OperationID, priorSHA
		q := o.Request.(xinsightconnector.DeliverMachineRequest)
		q.SourceInstance, q.SourceBindingSHA256 = f.source.SourceInstance(), sourceBinding
		q.Registration.AllowedIP = "127.0.0.1/32"
		q.RegistrationSHA256 = xinsightconnector.PublicCanonicalSHA256(q.Registration)
		q.CustodyReceipt.RegistrationSHA256 = q.RegistrationSHA256
		q.CustodyReceiptSHA256 = xinsightconnector.PublicCanonicalSHA256(q.CustodyReceipt)
		o.Request = q
		counterpart.operation, err = o.CanonicalJSON()
		require.NoError(t, err)
		processed, e := agent.RunOnce(t.Context())
		require.NoError(t, e)
		require.True(t, processed)
		terminal, e := xinsightconnector.DecodeControlResultV3(counterpart.acks[len(counterpart.acks)-1])
		require.NoError(t, e)
		require.Equal(t, "completed", terminal.Status)
	}
	// The real controller authorizes at most one policy grant per transaction.
	// Advance the declared bounded phases, rather than fabricating progress.
	for phase := range max(1, len(put.PolicyAccess)) {
		var beforeState, beforeProgress string
		require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT setup_state,setup_progress::text FROM xinsight_connector_installations WHERE installation_id=$1`, cp2bInstallationID).Scan(&beforeState, &beforeProgress))
		require.NoError(t, f.handler.AdvanceXInsightSetups(t.Context(), 32))
		if phase == 0 && len(put.PolicyAccess) > 1 {
			var afterState, afterProgress string
			require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT setup_state,setup_progress::text FROM xinsight_connector_installations WHERE installation_id=$1`, cp2bInstallationID).Scan(&afterState, &afterProgress))
			require.Equal(t, beforeState, afterState, "first real grant keeps provisioning state")
			require.NotEqual(t, beforeProgress, afterProgress, "changed progress must persist even when state is unchanged")
		}
	}
	var state string
	var grants int
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT setup_state FROM xinsight_connector_installations WHERE installation_id=$1`, cp2bInstallationID).Scan(&state))
	require.Equal(t, "waiting_data", state)
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM xinsight_policy_delegations)+(SELECT count(*) FROM xinsight_source_enrollments)`).Scan(&grants))
	require.Positive(t, grants, "exercise a paired installation with durable actual grants")
}

func normalSetupRow(t *testing.T, f normalSetupFixture) (string, string) {
	t.Helper()
	var row, revision string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT to_jsonb(i)::text,xmin::text FROM xinsight_connector_installations i WHERE installation_id=$1`, cp2bInstallationID).Scan(&row, &revision))
	return row, revision
}

// Every committed original row stays in this comparison. The known migration
// suffix and columns absent from the retained M127 fixture are projected out.
func normalSetupOriginalTables(t *testing.T, f normalSetupFixture) map[string]string {
	t.Helper()
	var names []string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT array_agg(tablename ORDER BY tablename) FROM pg_tables WHERE schemaname='public'`).Scan(&names))
	result := make(map[string]string, len(names))
	for _, name := range names {
		expr, where := "to_jsonb(t)", ""
		switch name {
		case "model_deployments":
			expr += "-'upstream_release_observation'-'upstream_observation_revision'"
		case "async_media_jobs":
			expr += "-'single_upstream_attempt'-'canonical_route'-'canonical_dispatch_route'" +
				"-'provider_task_id'-'provider_task_read_until'-'provider_status_reads'-'customer_price_reserved'"
		case "async_media_charge_facts":
			expr += "-'settlement_id'"
		case "model_operation_execution_support_bindings", "model_operation_public_execution_contract_extensions":
			where = " WHERE NOT (protocol_profile_version='1.0.0' AND (introduced_migration,operation_id,protocol_profile_id) IN (" +
				"('" + schemaauthority.OpenAIResponsesToolsHead + "','openai.responses.v1','unirouter.openai.responses.text-tools.v3')," +
				"('" + schemaauthority.NativeInlineJPEGHead + "','openai.responses.v1','unirouter.openai.responses.inline-jpeg.v1')," +
				"('" + schemaauthority.NativeInlineJPEGHead + "','anthropic.messages.v1','unirouter.anthropic.messages.inline-jpeg.v1')," +
				"('" + schemaauthority.CanonicalMediaJobHead + "','unirouter.media_jobs.v1','unirouter.openai.images.gpt-image.v1')," +
				"('" + schemaauthority.CanonicalMediaJobHead + "','unirouter.media_jobs.v1','unirouter.dashscope.images.qwen-3.v1')," +
				"('" + schemaauthority.CanonicalMediaJobHead + "','unirouter.media_jobs.v1','unirouter.minimax.images.h3.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.dashscope.video.wan-3.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.minimax.video.h3.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.glm.video.cogvideox-3.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.glm.images.glm-image.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.deepseek.tools.ocr.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.glm.ocr.layout.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.deepseek.tools.asr.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.deepseek.tools.tts.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.minimax.speech.asr-1.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.minimax.speech.2-8-turbo.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.glm.speech.asr-2512.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.glm.speech.tts.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.openai.audio.transcribe.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.mimo.audio.asr.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.mimo.audio.tts.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.dashscope.speech.asr-3-1.v1')," +
				"('" + schemaauthority.AsyncMediaProviderTaskHead + "','unirouter.media_jobs.v1','unirouter.dashscope.speech.tts-3-1.v1')))"
		case "schema_migrations":
			where = " WHERE version NOT IN ('" + strings.Join([]string{
				schemaauthority.UpstreamReleaseObservationHead,
				schemaauthority.UpstreamObservationRestoreHead,
				schemaauthority.UpgradeAdmissionRecoveryHead,
				schemaauthority.CustomerStandardPricingHead,
				schemaauthority.OpenAIResponsesToolsHead,
				schemaauthority.MediaChargeSourceHead,
				schemaauthority.NativeInlineJPEGHead,
				schemaauthority.CanonicalMediaJobHead,
				schemaauthority.AsyncMediaProviderTaskHead,
				schemaauthority.MediaCustomerSettlementHead,
				schemaauthority.MediaSpeechTokenSettlementHead,
			}, "','") + "')"
		}
		var raw string
		require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT COALESCE(jsonb_agg(`+expr+` ORDER BY (`+expr+`)::text),'[]')::text FROM `+pgx.Identifier{name}.Sanitize()+` t`+where).Scan(&raw))
		hash := sha256.Sum256([]byte(raw))
		result[name] = hex.EncodeToString(hash[:])
	}
	return result
}

func requireNormalSetupRowsPreservedAcrossCurrentUpgrade(t *testing.T, f normalSetupFixture, before map[string]string) {
	t.Helper()
	after := normalSetupOriginalTables(t, f)
	ledger, err := schemaauthority.ExpectedLedger(testutil.MigrationsDir(t))
	require.NoError(t, err)
	var actualLedger []string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT array_agg(version ORDER BY version) FROM schema_migrations`).Scan(&actualLedger))
	require.Equal(t, ledger, actualLedger, "upgrade must record the exact artifact ledger")
	var support, extensions int
	require.NoError(t, f.pool.QueryRow(t.Context(), `
		WITH new(migration,operation_id,public_path,profile_id,executor,delivery) AS (VALUES
		    ($1::text,'openai.responses.v1','/v1/responses','unirouter.openai.responses.text-tools.v3','unirouter.endpoint-profile-responses-tools-executor.v1','unirouter.public-responses-tools-delivery.v1'),
		    ($2::text,'openai.responses.v1','/v1/responses','unirouter.openai.responses.inline-jpeg.v1','unirouter.endpoint-profile-responses-inline-jpeg-executor.v1','unirouter.public-responses-tools-delivery.v1'),
		    ($2::text,'anthropic.messages.v1','/v1/messages','unirouter.anthropic.messages.inline-jpeg.v1','unirouter.endpoint-profile-messages-inline-jpeg-executor.v1','unirouter.public-anthropic-messages-tools-delivery.v1'))
		SELECT (SELECT count(*) FROM new n JOIN model_operation_execution_support_bindings s
		           ON (s.operation_id,s.public_path,s.protocol_profile_id,s.executor_contract_version)=(n.operation_id,n.public_path,n.profile_id,n.executor)
		         WHERE s.introduced_migration=n.migration AND s.protocol_profile_version='1.0.0'),
		       (SELECT count(*) FROM new n JOIN model_operation_public_execution_contract_extensions e
		           ON (e.operation_id,e.public_path,e.protocol_profile_id,e.executor_contract_version,e.delivery_contract_version)=(n.operation_id,n.public_path,n.profile_id,n.executor,n.delivery)
		         WHERE e.introduced_migration=n.migration AND e.protocol_profile_version='1.0.0'
		           AND e.charge_contract_version='unirouter.provider-final-token-charge.v1'
		           AND e.idempotency_contract_version='unirouter.public-at-most-once.v1')`,
		schemaauthority.OpenAIResponsesToolsHead, schemaauthority.NativeInlineJPEGHead).Scan(&support, &extensions))
	require.Equal(t, 3, support)
	require.Equal(t, 3, extensions)
	empty := fmt.Sprintf("%x", sha256.Sum256([]byte("[]")))
	for _, table := range []string{"customer_price_table_versions", "customer_price_binding_versions", "customer_charge_quote_receipts", "model_deployment_async_probe_tasks", "async_media_customer_reservations"} {
		require.NotContains(t, before, table)
		require.Equal(t, empty, after[table], "upgrade must add the new table empty: %s", table)
		delete(after, table)
	}
	require.Equal(t, before, after, "protected M127 rows must survive the full upgrade")
}

func TestXInsightNormalSetupPairedReconciliationPreservesM127AndM128RowsIntegration(t *testing.T) {
	f := normalSetupM127Fixture(t)
	pairNormalSetup(t, f)
	before := normalSetupOriginalTables(t, f)
	row, revision := normalSetupRow(t, f)
	for cycle := 0; cycle < 3; cycle++ {
		require.NoError(t, f.handler.AdvanceXInsightSetups(t.Context(), 32))
		current, currentRevision := normalSetupRow(t, f)
		require.Equal(t, row, current, "unchanged reconciliation must preserve every field, including updated_at")
		require.Equal(t, revision, currentRevision, "a semantic no-op must not issue a row UPDATE")
	}
	require.Equal(t, before, normalSetupOriginalTables(t, f))
	require.NoError(t, migrate.RunExistingThrough(t.Context(), f.pool, testutil.MigrationsDir(t), schemaauthority.UpstreamReleaseObservationHead))
	var head string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT max(version) FROM schema_migrations`).Scan(&head))
	require.Equal(t, schemaauthority.UpstreamReleaseObservationHead, head)
	require.Equal(t, before, normalSetupOriginalTables(t, f), "actual populated predecessor rows survive M128")
	for cycle := 0; cycle < 3; cycle++ {
		require.NoError(t, f.handler.AdvanceXInsightSetups(t.Context(), 32))
		require.Equal(t, before, normalSetupOriginalTables(t, f), "new-writer setup cycles must preserve all original table facts")
		current, currentRevision := normalSetupRow(t, f)
		require.Equal(t, row, current)
		require.Equal(t, revision, currentRevision)
	}
}

func TestXInsightNormalSetupPairedReconciliationRetainsTransitionsAndFreshAuthorityIntegration(t *testing.T) {
	f := newNormalSetupFixture(t)
	pairNormalSetup(t, f)
	_, err := f.pool.Exec(t.Context(), `UPDATE xinsight_connector_installations SET setup_state='provisioning' WHERE installation_id=$1`, cp2bInstallationID)
	require.NoError(t, err)
	before, _ := normalSetupRow(t, f)
	require.NoError(t, f.handler.AdvanceXInsightSetups(t.Context(), 32))
	after, revision := normalSetupRow(t, f)
	require.NotEqual(t, before, after, "a real state transition must still persist")
	var state string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT setup_state FROM xinsight_connector_installations WHERE installation_id=$1`, cp2bInstallationID).Scan(&state))
	require.Equal(t, "waiting_data", state)
	require.NoError(t, f.handler.AdvanceXInsightSetups(t.Context(), 32))
	current, currentRevision := normalSetupRow(t, f)
	require.Equal(t, after, current)
	require.Equal(t, revision, currentRevision)
	_, err = f.pool.Exec(t.Context(), `UPDATE users SET status='disabled' WHERE id=$1`, f.actorID)
	require.NoError(t, err)
	require.Error(t, f.handler.CheckXInsightSetupControlAuthority(t.Context(), cp2bInstallationID))
	require.NoError(t, f.handler.AdvanceXInsightSetups(t.Context(), 32))
	var issue string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT setup_state,setup_progress->>'issue' FROM xinsight_connector_installations WHERE installation_id=$1`, cp2bInstallationID).Scan(&state, &issue))
	require.Equal(t, "needs_action", state)
	require.Equal(t, "human_authority_changed", issue)
}

func TestXInsightNormalSetupRecoveryOracleActualPairedM128Integration(t *testing.T) {
	f := normalSetupM127Fixture(t)
	pairNormalSetup(t, f)
	type observation struct {
		Row         map[string]json.RawMessage `json:"row"`
		StableSHA   string                     `json:"stable_sha256"`
		ProgressSHA string                     `json:"progress_sha256"`
		Clock       string                     `json:"clock"`
	}
	observe := func() observation {
		var raw []byte
		require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT jsonb_build_object('row',to_jsonb(t),
 'stable_sha256',encode(sha256(convert_to((to_jsonb(t)-'updated_at')::text,'UTF8')),'hex'),
 'progress_sha256',encode(sha256(convert_to(setup_progress::text,'UTF8')),'hex'),'clock',clock_timestamp())
 FROM xinsight_connector_installations t WHERE installation_id=$1`, cp2bInstallationID).Scan(&raw))
		var out observation
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}
	original := observe()
	before := normalSetupOriginalTables(t, f)
	require.NoError(t, migrate.RunExisting(t.Context(), f.pool, testutil.MigrationsDir(t)))
	var start time.Time
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT clock_timestamp()`).Scan(&start))
	// With the old-code overlay this invokes the actual old controller's
	// no-op UPDATE after M128; no terminal/grant/progress row is fabricated.
	require.NoError(t, f.handler.AdvanceXInsightSetups(t.Context(), 32))
	current := observe()
	expectOldTick := os.Getenv("RECOVERY_EXPECT_OLD_SETUP_TICK") == "1"
	if expectOldTick {
		require.NotEqual(t, string(original.Row["updated_at"]), string(current.Row["updated_at"]))
	} else {
		require.Equal(t, string(original.Row["updated_at"]), string(current.Row["updated_at"]))
		requireNormalSetupRowsPreservedAcrossCurrentUpgrade(t, f, before)
	}
	plan := map[string]any{
		"allowed_row": map[string]any{
			"installation_id": original.Row["installation_id"], "org_id": original.Row["org_id"], "project_id": original.Row["project_id"],
			"updated_at": original.Row["updated_at"], "setup_state": original.Row["setup_state"],
			"setup_progress_sha256": original.ProgressSHA, "all_other_columns_sha256": original.StableSHA,
		},
		// This local DB boundary tests timestamp arithmetic, not Docker startup.
		"writer": map[string]string{"started_at": start.UTC().Format(time.RFC3339Nano)},
	}
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repo := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	script := `import importlib.util,json,sys
from pathlib import Path
s=importlib.util.spec_from_file_location("actual_recovery",Path(sys.argv[1])/"deploy/customer/recovery_resume.py")
m=importlib.util.module_from_spec(s);s.loader.exec_module(m)
v=json.loads(sys.stdin.read())
try:
 m.setup_delta(v["source"],v["current"],v["plan"]); accepted=True
except m.RecoveryError: accepted=False
print(json.dumps({"accepted":accepted,"projection":m.conditional_row_projection(v["plan"]["allowed_row"]["installation_id"])}))`
	oracle := func(value observation) (bool, string) {
		input, err := json.Marshal(map[string]any{"source": original, "current": value, "plan": plan})
		require.NoError(t, err)
		command := exec.CommandContext(t.Context(), "/usr/bin/python3", "-I", "-B", "-c", script, repo)
		command.Env = []string{"PATH=" + os.Getenv("PATH")}
		command.Stdin = bytes.NewReader(input)
		var out, diagnostics bytes.Buffer
		command.Stdout, command.Stderr = &out, &diagnostics
		require.NoError(t, command.Run(), "recovery oracle failed: %s", diagnostics.String())
		var result struct {
			Accepted   bool   `json:"accepted"`
			Projection string `json:"projection"`
		}
		require.NoError(t, json.Unmarshal(out.Bytes(), &result))
		return result.Accepted, result.Projection
	}
	accepted, projection := oracle(current)
	require.Equal(t, expectOldTick, accepted, "the current fix needs no recovery; the exact old timestamp-only drift is recognized")
	var projected string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT COALESCE(jsonb_agg(`+projection+` ORDER BY (`+projection+`)::text),'[]')::text FROM xinsight_connector_installations t`).Scan(&projected))
	// Execute the actual production CASE expression on PostgreSQL, and compare
	// to the retained real row with just the one permitted field removed.
	originalRow := make(map[string]json.RawMessage, len(original.Row))
	for k, v := range original.Row {
		if k != "updated_at" {
			originalRow[k] = v
		}
	}
	want, err := json.Marshal([]map[string]json.RawMessage{originalRow})
	require.NoError(t, err)
	require.JSONEq(t, string(want), projected)
	bad := current
	bad.Row = make(map[string]json.RawMessage, len(current.Row))
	for k, v := range current.Row {
		bad.Row[k] = v
	}
	bad.Row["control_fence"] = json.RawMessage(`999`)
	accepted, _ = oracle(bad)
	require.False(t, accepted, "a changed authority field never becomes an allowed timestamp delta")
	bad = current
	bad.Clock = "2000-01-01T00:00:00Z"
	accepted, _ = oracle(bad)
	require.False(t, accepted, "a future timestamp must fail")
}

func TestRecoverySessionGCActualPairedUpgradeAndCleanupIntegration(t *testing.T) {
	for _, scenario := range []string{"expired", "live", "at_cutoff", "after_cutoff", "mixed"} {
		t.Run(scenario, func(t *testing.T) {
			f := normalSetupM127Fixture(t)
			pairNormalSetup(t, f)
			// Only this test's newly isolated synthetic database is changed.
			_, err := f.pool.Exec(t.Context(), `DELETE FROM admin_sessions`)
			require.NoError(t, err)
			_, err = f.pool.Exec(t.Context(), `INSERT INTO admin_sessions(user_id,sid_hash,issued_at,expires_at)
VALUES($1,decode(repeat('31',32),'hex'),now()-interval '2 hours',now()-interval '1 hour')`, f.actorID)
			require.NoError(t, err)
			require.NoError(t, migrate.RunExisting(t.Context(), f.pool, testutil.MigrationsDir(t)))
			require.NoError(t, f.handler.AdvanceXInsightSetups(t.Context(), 32))
			var started time.Time
			require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT clock_timestamp()`).Scan(&started))
			cutoff := started.UTC().Truncate(time.Microsecond).Format("2006-01-02T15:04:05.000000-07:00")
			if started.Nanosecond() == 0 {
				cutoff = started.UTC().Format("2006-01-02T15:04:05-07:00")
			}
			if scenario == "live" || scenario == "mixed" {
				if scenario == "live" {
					_, err = f.pool.Exec(t.Context(), `UPDATE admin_sessions SET expires_at=now()+interval '1 hour'`)
				} else {
					_, err = f.pool.Exec(t.Context(), `INSERT INTO admin_sessions(user_id,sid_hash,issued_at,expires_at)
VALUES($1,decode(repeat('32',32),'hex'),now()-interval '1 hour',now()+interval '1 hour')`, f.actorID)
				}
				require.NoError(t, err)
			}
			if scenario == "at_cutoff" || scenario == "after_cutoff" {
				expires := started
				if scenario == "after_cutoff" {
					expires = expires.Add(time.Microsecond)
				}
				_, err = f.pool.Exec(t.Context(), `UPDATE admin_sessions SET expires_at=$1`, expires)
				require.NoError(t, err)
			}
			conn, err := f.pool.Acquire(t.Context())
			require.NoError(t, err)
			defer conn.Release()
			_, err = conn.Exec(t.Context(), `CREATE TEMP TABLE original_admin_sessions AS TABLE admin_sessions`)
			require.NoError(t, err)
			_, file, _, ok := runtime.Caller(0)
			require.True(t, ok)
			repo := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
			script := `import importlib.util,json,sys
from pathlib import Path
s=importlib.util.spec_from_file_location("actual_recovery",Path(sys.argv[1])/"deploy/customer/recovery_resume.py")
m=importlib.util.module_from_spec(s);s.loader.exec_module(m)
v=json.loads(sys.stdin.read())
if v["action"]=="query":print(json.dumps({"query":m.session_probe_query(v["cutoff"])}))
else:
 try:
  missing,reference,proof=m.session_gc_delta(v["source"],v["current"],v["plan"],v["source"]["table"])
  print(json.dumps({"accepted":True,"reference":reference,"where":m.session_source_projection(missing)[1],"proof":proof}))
 except m.RecoveryError:print(json.dumps({"accepted":False}))`
			bridge := func(input map[string]any) map[string]json.RawMessage {
				wire, e := json.Marshal(input)
				require.NoError(t, e)
				command := exec.CommandContext(t.Context(), "/usr/bin/python3", "-I", "-B", "-c", script, repo)
				command.Env = []string{"PATH=" + os.Getenv("PATH")}
				command.Stdin = bytes.NewReader(wire)
				var out, diagnostic bytes.Buffer
				command.Stdout, command.Stderr = &out, &diagnostic
				require.NoError(t, command.Run(), "oracle process failed: %s", diagnostic.String())
				var result map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(out.Bytes(), &result))
				return result
			}
			var query string
			require.NoError(t, json.Unmarshal(bridge(map[string]any{"action": "query", "cutoff": cutoff})["query"], &query))
			// Execute the unchanged production multi-statement READ ONLY query
			// through native simple protocol, retaining only its hash observations.
			probe := func(text string) map[string]json.RawMessage {
				results, e := conn.Conn().PgConn().Exec(t.Context(), text).ReadAll()
				require.NoError(t, e)
				var raw []byte
				for _, r := range results {
					if len(r.Rows) == 1 && len(r.Rows[0]) == 1 {
						raw = r.Rows[0][0]
					}
				}
				var result map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(raw, &result))
				return result
			}
			sourceQuery := strings.Replace(query, "FROM admin_sessions t", "FROM original_admin_sessions t", 1)
			original := probe(sourceQuery)
			plan := map[string]any{"writer": map[string]string{"started_at": started.UTC().Format(time.RFC3339Nano)},
				"allowed_session_gc": map[string]any{"table": "admin_sessions", "source_table": original["table"], "max_removed": 1, "expires_before": cutoff}}
			input := func(current map[string]json.RawMessage) map[string]any {
				return map[string]any{"action": "delta", "source": original, "current": current, "plan": plan}
			}
			// Invoke the actual production cleanup; no SQL imitation of deletion.
			require.NoError(t, f.handler.CleanupOldData(t.Context(), 30))
			current := probe(query)
			result := bridge(input(current))
			accepted := string(result["accepted"]) == "true"
			require.Equal(t, scenario == "expired" || scenario == "live", accepted)
			if !accepted {
				return
			}
			var where string
			require.NoError(t, json.Unmarshal(result["where"], &where))
			projected := probe(strings.Replace(sourceQuery, "FROM original_admin_sessions t", "FROM original_admin_sessions t"+where, 1))
			require.JSONEq(t, string(result["reference"]), string(projected["table"]), "expected fingerprint must be derived from original rows")
			require.JSONEq(t, string(result["reference"]), string(current["table"]))
			if scenario == "live" {
				_, err = f.pool.Exec(t.Context(), `UPDATE admin_sessions SET revoked_at=now()`)
				require.NoError(t, err)
				require.Equal(t, "false", string(bridge(input(probe(query)))["accepted"]), "a retained live row change refuses")
				_, err = f.pool.Exec(t.Context(), `DELETE FROM admin_sessions`)
				require.NoError(t, err)
				require.Equal(t, "false", string(bridge(input(probe(query)))["accepted"]), "missing live row refuses")
			} else {
				_, err = f.pool.Exec(t.Context(), `INSERT INTO admin_sessions(user_id,sid_hash,issued_at,expires_at)
VALUES($1,decode(repeat('33',32),'hex'),now()-interval '2 hours',now()-interval '1 hour')`, f.actorID)
				require.NoError(t, err)
				require.Equal(t, "false", string(bridge(input(probe(query)))["accepted"]), "a newly added expired row refuses")
			}
		})
	}
}

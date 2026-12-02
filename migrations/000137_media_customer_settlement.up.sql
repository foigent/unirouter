BEGIN;

SELECT pg_advisory_xact_lock(86420517831702491);
LOCK TABLE runtime_generations, runtime_ingress_changes, schema_migrations IN SHARE ROW EXCLUSIVE MODE NOWAIT;

DO $$
BEGIN
    IF (SELECT max(version) FROM schema_migrations) IS DISTINCT FROM '000136_async_media_provider_task' THEN
        RAISE EXCEPTION 'M137 requires exact M136 predecessor';
    END IF;
    IF EXISTS (SELECT 1 FROM runtime_generations WHERE state <> 'stopped' OR ingress_state <> 'absent')
       OR EXISTS (SELECT 1 FROM runtime_ingress_changes WHERE status NOT IN ('applied', 'cancelled'))
       OR EXISTS (
           SELECT 1 FROM runtime_ingress_changes c
           WHERE c.status='cancelled' AND NOT EXISTS (
               SELECT 1 FROM runtime_ingress_changes n WHERE n.predecessor_id=c.change_id
                 AND n.change_id=c.change_id || '-withdrawn' AND n.status='applied' AND n.membership_after='[]'::jsonb
           )
       ) OR EXISTS (
           SELECT 1 FROM runtime_ingress_changes c
           WHERE NOT EXISTS (SELECT 1 FROM runtime_ingress_changes n WHERE n.predecessor_id=c.change_id)
             AND c.membership_after <> '[]'::jsonb
       ) THEN
        RAISE EXCEPTION 'M137 requires stopped writers and completed empty ingress';
    END IF;
END $$;

LOCK TABLE async_media_jobs, async_media_charge_facts IN SHARE ROW EXCLUSIVE MODE NOWAIT;
ALTER TABLE async_media_jobs ADD COLUMN customer_price_reserved BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE async_media_customer_reservations (
    job_id VARCHAR(48) PRIMARY KEY,
    org_id BIGINT NOT NULL,
    project_id BIGINT NOT NULL,
    request_id VARCHAR(64) NOT NULL,
    table_ref VARCHAR(160) NOT NULL,
    table_version BIGINT NOT NULL,
    binding_revision BIGINT NOT NULL,
    upstream_model TEXT NOT NULL,
    protocol_profile TEXT NOT NULL,
    protocol_version TEXT NOT NULL,
    size_class TEXT NOT NULL,
    meter TEXT NOT NULL CHECK (meter IN ('output_images','recognized_pages','output_video_milliseconds')),
    maximum_quantity BIGINT NOT NULL CHECK (maximum_quantity > 0),
    amount_per_unit_micros BIGINT NOT NULL CHECK (amount_per_unit_micros >= 0),
    unit_quantity BIGINT NOT NULL CHECK (unit_quantity > 0),
    ceiling_micros BIGINT NOT NULL CHECK (ceiling_micros >= 0),
    state TEXT NOT NULL,
    release_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    finalized_at TIMESTAMPTZ,
    settlement_id BIGINT UNIQUE REFERENCES transactions(id),
    UNIQUE(org_id, request_id),
    FOREIGN KEY (job_id, org_id, project_id) REFERENCES async_media_jobs(job_id, org_id, project_id),
    FOREIGN KEY (project_id, org_id) REFERENCES projects(id, org_id),
    FOREIGN KEY (org_id, table_ref, table_version) REFERENCES customer_price_table_versions,
    FOREIGN KEY (org_id, project_id, binding_revision) REFERENCES customer_price_binding_versions(org_id, scope_project_id, revision),
    CHECK ((state='reserved' AND finalized_at IS NULL AND settlement_id IS NULL AND release_reason='')
        OR (state='released' AND finalized_at IS NOT NULL AND settlement_id IS NULL
            AND release_reason IN ('job_not_delivered','provider_units_unconfirmed','customer_authorization_exceeded'))
        OR (state='settled' AND finalized_at IS NOT NULL AND settlement_id IS NOT NULL AND release_reason=''))
);

CREATE FUNCTION protect_async_media_customer_reservation() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' AND OLD.state='reserved' AND NEW.state IN ('settled','released')
       AND (to_jsonb(OLD) - 'state' - 'finalized_at' - 'settlement_id' - 'release_reason') =
           (to_jsonb(NEW) - 'state' - 'finalized_at' - 'settlement_id' - 'release_reason') THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'media customer fund evidence is immutable';
END $$;
CREATE TRIGGER async_media_customer_reservation_immutable
    BEFORE UPDATE OR DELETE ON async_media_customer_reservations
    FOR EACH ROW EXECUTE FUNCTION protect_async_media_customer_reservation();

ALTER TABLE async_media_charge_facts ADD COLUMN settlement_id BIGINT UNIQUE REFERENCES transactions(id),
    DROP CONSTRAINT async_media_charge_amount_check,
    ADD CONSTRAINT async_media_charge_amount_check CHECK (
        (amount_state='pricing_pending_media_rate_card' AND amount_micros IS NULL AND settlement_id IS NULL)
        OR (amount_state='charged' AND amount_micros IS NOT NULL AND amount_micros>=0 AND settlement_id IS NOT NULL)
    );

CREATE OR REPLACE FUNCTION public.verify_source_budget_coverage_commit() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE c execution_source_budget_coverage%ROWTYPE; m JSONB; ledger TEXT[]; certified_ledger TEXT[];
BEGIN
    SELECT * INTO c FROM execution_source_budget_coverage WHERE coverage_epoch=NEW.coverage_epoch;
    SELECT array_agg(version::text ORDER BY version) INTO ledger FROM schema_migrations;
    IF ledger[cardinality(ledger)]='000137_media_customer_settlement' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000136_async_media_provider_task' THEN
        RAISE EXCEPTION 'budget coverage requires exact M137 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000136_async_media_provider_task' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000135_canonical_media_job_authority' THEN
        RAISE EXCEPTION 'budget coverage requires exact M136 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000135_canonical_media_job_authority' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000134_native_inline_jpeg_public_bindings' THEN
        RAISE EXCEPTION 'budget coverage requires exact M135 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000134_native_inline_jpeg_public_bindings' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000133_media_charge_source_facts' THEN
        RAISE EXCEPTION 'budget coverage requires exact M134 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000133_media_charge_source_facts' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000132_openai_responses_client_tools' THEN
        RAISE EXCEPTION 'budget coverage requires exact M133 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000132_openai_responses_client_tools' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000131_customer_standard_pricing' THEN
        RAISE EXCEPTION 'budget coverage requires exact M132 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000131_customer_standard_pricing' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000130_upgrade_admission_recovery' THEN
        RAISE EXCEPTION 'budget coverage requires exact M131 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000130_upgrade_admission_recovery' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000129_upstream_observation_restore_namespace' THEN
        RAISE EXCEPTION 'budget coverage requires exact M130 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000129_upstream_observation_restore_namespace' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000128_upstream_release_observation' THEN
        RAISE EXCEPTION 'budget coverage requires exact M129 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    IF ledger[cardinality(ledger)]='000128_upstream_release_observation' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000127_xinsight_communication_policy' THEN
        RAISE EXCEPTION 'budget coverage requires exact M128 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
    END IF;
    certified_ledger := ledger;
    IF ledger[cardinality(ledger)]='000127_xinsight_communication_policy' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000126_commercial_license_retirement' THEN
        RAISE EXCEPTION 'budget coverage requires exact M127 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
      certified_ledger := ledger;
    END IF;
    IF ledger[cardinality(ledger)]='000126_commercial_license_retirement' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000125_xinsight_control_credential_lifecycle' THEN
        RAISE EXCEPTION 'budget coverage requires exact M126 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
      certified_ledger := ledger;
    END IF;
    IF ledger[cardinality(ledger)]='000125_xinsight_control_credential_lifecycle' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000124_xinsight_receiver_adoption' THEN
        RAISE EXCEPTION 'budget coverage requires exact M125 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
      certified_ledger := ledger;
    END IF;
    IF ledger[cardinality(ledger)]='000124_xinsight_receiver_adoption' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000123_xinsight_policy_delegation' THEN
        RAISE EXCEPTION 'budget coverage requires exact M124 predecessor'; END IF;
      ledger := ledger[1:cardinality(ledger)-1];
      certified_ledger := ledger;
    END IF;
    IF ledger[cardinality(ledger)]='000123_xinsight_policy_delegation' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000122_scoped_content_policy'
         OR ledger[cardinality(ledger)-2] IS DISTINCT FROM '000121_gateway_pre_dispatch_terminal'
         OR ledger[cardinality(ledger)-3] IS DISTINCT FROM '000120_unpublished_content_reclamation'
         OR ledger[cardinality(ledger)-4] IS DISTINCT FROM '000119_execution_content_capture' THEN
        RAISE EXCEPTION 'budget coverage requires exact M123 predecessor'; END IF;
      certified_ledger := ledger[:cardinality(ledger)-5];
    ELSIF ledger[cardinality(ledger)]='000122_scoped_content_policy' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000121_gateway_pre_dispatch_terminal'
         OR ledger[cardinality(ledger)-2] IS DISTINCT FROM '000120_unpublished_content_reclamation'
         OR ledger[cardinality(ledger)-3] IS DISTINCT FROM '000119_execution_content_capture' THEN
        RAISE EXCEPTION 'budget coverage requires exact M122 predecessor'; END IF;
      certified_ledger := ledger[:cardinality(ledger)-4];
    ELSIF ledger[cardinality(ledger)]='000121_gateway_pre_dispatch_terminal' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000120_unpublished_content_reclamation'
         OR ledger[cardinality(ledger)-2] IS DISTINCT FROM '000119_execution_content_capture' THEN
        RAISE EXCEPTION 'budget coverage requires exact M121 predecessor'; END IF;
      certified_ledger := ledger[:cardinality(ledger)-3];
    ELSIF ledger[cardinality(ledger)]='000120_unpublished_content_reclamation' THEN
      IF ledger[cardinality(ledger)-1] IS DISTINCT FROM '000119_execution_content_capture' THEN
        RAISE EXCEPTION 'budget coverage requires exact M120 predecessor'; END IF;
      certified_ledger := ledger[:cardinality(ledger)-2];
    ELSIF ledger[cardinality(ledger)]='000119_execution_content_capture' THEN
      certified_ledger := ledger[:cardinality(ledger)-1];
    END IF;
    IF c.state IS DISTINCT FROM 'certified' OR c.support_manifest_sha256 IS DISTINCT FROM encode(sha256(c.support_manifest_bytes),'hex')
       OR certified_ledger[cardinality(certified_ledger)] IS DISTINCT FROM '000118_source_budget_snapshots'
       OR c.schema_ledger_sha256 IS DISTINCT FROM encode(sha256(convert_to(array_to_string(certified_ledger,E'\n'),'UTF8')),'hex') THEN
      RAISE EXCEPTION 'budget coverage requires verified support proof in the migration transaction'; END IF;
    m := convert_from(c.support_manifest_bytes,'UTF8')::jsonb;
    IF COALESCE((m->'schema_heads' ? '000118_source_budget_snapshots'),false)=false OR COALESCE((m->'implementations' @>
       '[{"kind":"source_budgets","id":"unirouter.budget-snapshot.v1"},{"kind":"financial_journal","id":"unirouter.gateway-financial-journal.v2"}]'::jsonb),false)=false THEN
      RAISE EXCEPTION 'budget coverage support proof lacks the writer or snapshot contract'; END IF;
    RETURN NEW;
END $$;

COMMIT;

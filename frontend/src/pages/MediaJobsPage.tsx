import '../i18n/monitoring';
import { translate as t, useI18n } from '../i18n';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Banner,
  Button,
  Descriptions,
  Select,
  Space,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import type { MessageKey } from '../i18n/catalog';
import { api, ApiError } from '../api/client';
import {
  authzContextForUser,
  canInvokeProject,
  canonicalProjectMembershipRole,
  isOrgAdminRole,
  organizationRoleForUser,
} from '../navigation';
import { useAuthStore } from '../store/auth';
import { EmptyState, MetricTile, MoneyText, PageHeader } from '../ui';
import { projectOption } from '../utils/projectDisplay';

const { Text, Title } = Typography;

interface Project {
  id: number;
  org_id: number;
  name: string;
  slug?: string;
  status: string;
  current_user_membership_role?: string;
}

interface Lifecycle {
  admission: string;
  queue: string;
  lease: string;
  execution: string;
  provider_outcome: string;
  cancellation: string;
  object: string;
  settlement: string;
}

interface UnitObservation {
  class: string;
  quantity?: string | null;
  authority: string;
  finality: string;
  charge_state: string;
}

interface MediaJob {
  contract_version: string;
  job_id: string;
  scope: { org_id: number; project_id: number };
  request_id: string;
  client_request_id?: string;
  operation: string;
  profile_id: string;
  requested_model: string;
  routing_model: string;
  mapped_model?: string;
  request_sha256: string;
  request_expires_at?: string;
  request_cleared_at?: string;
  execution_storage_mode?: string;
  content_policy_ref?: string;
  content_policy_version?: string;
  lifecycle: Lifecycle;
  attempt: number;
  max_attempts: number;
  lease_fence: number;
  lease_expires_at?: string;
  next_attempt_at: string;
  output?: {
    content_sha256: string;
    media_type: string;
    size_bytes: number;
    persisted_at?: string;
    expires_at?: string;
    purged_at?: string;
  };
  charge_fact?: {
    fact_id: string;
    trigger: string;
    amount_state: string;
    amount_micros?: string;
    currency?: string;
    settlement_ref?: string;
    units?: UnitObservation[] | null;
    recorded_at: string;
  };
  error_code?: string;
  created_at: string;
  updated_at: string;
  started_at?: string;
  terminal_at?: string;
}

interface RuntimeContract {
  contract_version: string;
  profile_id: string;
  retention: string;
  video_enabled: boolean;
  runtime_enabled: boolean;
  admission_enabled: boolean;
  charge_trigger: string;
  amount_state: string;
}

type OutputKind = 'image' | 'video' | 'audio' | 'text';
type OutputPreview = { target: string } & (
  { kind: 'image' | 'video' | 'audio'; url: string } | { kind: 'text'; text: string }
);

const binaryPreviewLimit = 32 * 1024 * 1024;
const transcriptPreviewLimit = 1024 * 1024;
const outputKinds = new Map<string, OutputKind>([
  ['image/png', 'image'],
  ['image/jpeg', 'image'],
  ['image/webp', 'image'],
  ['video/mp4', 'video'],
  ['audio/mpeg', 'audio'],
  ['audio/wav', 'audio'],
  ['text/plain', 'text'],
]);

const mediaOperationLabels = new Map<string, MessageKey>([
  ['text_to_image', '文生图'],
  ['text_to_video', '文生视频'],
  ['image_to_text', '图片文字识别（OCR）'],
  ['speech_to_text', '语音转写'],
  ['text_to_speech', '语音合成'],
]);

// These labels follow the media charge contract.
const mediaUnitLabels = new Map<string, { label: MessageKey; unit?: MessageKey }>([
  ['input_tokens', { label: '输入总 Token' }],
  ['input_text_tokens', { label: '输入文本 Token' }],
  ['input_image_tokens', { label: '输入图像 Token' }],
  ['input_audio_tokens', { label: '输入音频 Token' }],
  ['output_tokens', { label: '输出总 Token' }],
  ['output_image_tokens', { label: '输出图像 Token' }],
  ['input_images', { label: '输入图片数' }],
  ['output_images', { label: '输出图片数' }],
  ['input_video_milliseconds', { label: '输入视频时长', unit: '毫秒' }],
  ['output_video_milliseconds', { label: '输出视频时长', unit: '毫秒' }],
  ['input_audio_milliseconds', { label: '输入音频时长', unit: '毫秒' }],
  ['input_billable_characters', { label: '计价输入字符数' }],
  ['recognized_pages', { label: '识别页数' }],
]);

function formatMediaQuantity(raw: UnitObservation['quantity'], locale: string) {
  if (typeof raw !== 'string' || !/^(0|[1-9][0-9]{0,18})$/.test(raw)) return null;
  const quantity = BigInt(raw);
  return quantity <= 9_223_372_036_854_775_807n ? quantity.toLocaleString(locale) : null;
}

function outputMediaType(value?: string) {
  const mediaType = value?.trim().toLowerCase() || '';
  return /^text\/plain\s*;\s*charset\s*=\s*(?:utf-8|"utf-8")$/.test(mediaType)
    ? 'text/plain'
    : mediaType;
}

function responseData<T>(value: unknown): T[] {
  if (Array.isArray(value)) return value as T[];
  if (value && typeof value === 'object') {
    const data = (value as { data?: unknown }).data;
    if (Array.isArray(data)) return data as T[];
  }
  return [];
}

function displayTime(value?: string) {
  if (!value) return '—';
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? value : parsed.toLocaleString();
}

function lifecycleColor(value: string) {
  if (['succeeded', 'persisted', 'charge_fact_recorded'].includes(value)) return 'green';
  if (['failed', 'purged', 'not_created'].includes(value)) return 'red';
  if (['requested', 'queued', 'leased', 'running', 'purge_pending'].includes(value)) return 'orange';
  return 'grey';
}

function outputReadable(job: MediaJob, nowMilliseconds: number) {
  if (job.lifecycle.object !== 'persisted' || !job.output?.expires_at) return false;
  const expiresAt = Date.parse(job.output.expires_at);
  return Number.isFinite(expiresAt) && nowMilliseconds < expiresAt;
}

export default function MediaJobsPage() {
  const { locale } = useI18n();
  const user = useAuthStore((state) => state.user);
  const organizationRole = organizationRoleForUser(user);
  const [projects, setProjects] = useState<Project[]>([]);
  const [projectsLoading, setProjectsLoading] = useState(true);
  const [projectID, setProjectID] = useState<number>();
  const [contract, setContract] = useState<RuntimeContract | null>(null);
  const [jobs, setJobs] = useState<MediaJob[]>([]);
  const [selectedID, setSelectedID] = useState('');
  const [loading, setLoading] = useState(false);
  const [contentLoading, setContentLoading] = useState(false);
  const [outputPreview, setOutputPreview] = useState<OutputPreview | null>(null);
  const [error, setError] = useState<{ key: MessageKey; status?: number; detail?: string } | null>(null);
  const [clock, setClock] = useState(() => Date.now());
  const selected = useMemo(
    () => jobs.find((job) => job.job_id === selectedID && job.scope.project_id === projectID)
      || jobs.find((job) => job.scope.project_id === projectID) || null,
    [jobs, selectedID, projectID],
  );
  const operationLabel = mediaOperationLabels.get(selected?.operation ?? '');
  const chargeFact = selected?.charge_fact;
  const settledAmount = chargeFact?.amount_state === 'charged'
    && chargeFact.currency === 'CNY'
    && typeof chargeFact.amount_micros === 'string'
    && /^(0|[1-9][0-9]*)$/.test(chargeFact.amount_micros)
    && /^media_settlement_[a-f0-9]{32}$/.test(chargeFact.settlement_ref ?? '')
    ? chargeFact.amount_micros
    : undefined;
  let pricingStatus: MessageKey = '计价状态未确认';
  if (chargeFact?.amount_state === 'pricing_pending_media_rate_card') pricingStatus = '待媒体价目表';
  if (settledAmount !== undefined) pricingStatus = '已结算';
  const observedUnits = chargeFact?.units ?? [];
  const selectedProject = projects.find((project) => project.id === projectID);
  const selectedProjectMembershipRole = canonicalProjectMembershipRole(selectedProject?.current_user_membership_role);
  const selectedProjectAuthz = authzContextForUser(user, selectedProjectMembershipRole, true);
  const outputURLRef = useRef('');
  const jobsRequestVersion = useRef(0);
  const outputRequestVersion = useRef(0);
  const currentProjectID = useRef(projectID);
  currentProjectID.current = projectID;
  const canCancel = canInvokeProject(selectedProjectAuthz) && selected?.lifecycle.execution !== 'terminal';
  const selectedOutputReadable = Boolean(selected && outputReadable(selected, clock));
  const output = selected?.output;
  const mediaType = outputMediaType(output?.media_type);
  const outputKind = outputKinds.get(mediaType);
  const outputSize = output?.size_bytes ?? 0;
  const previewLimit = outputKind === 'text' ? transcriptPreviewLimit : binaryPreviewLimit;
  const previewSupported = Boolean(outputKind && Number.isSafeInteger(outputSize) && outputSize > 0 && outputSize <= previewLimit);
  const previewTarget = selected && output && selectedOutputReadable && previewSupported
    ? JSON.stringify([selected.scope.org_id, selected.scope.project_id, selected.job_id, output.content_sha256, output.expires_at, mediaType, outputSize])
    : '';
  const currentPreviewTarget = useRef(previewTarget);
  currentPreviewTarget.current = previewTarget;
  const preview = previewTarget && outputPreview?.target === previewTarget ? outputPreview : null;
  const nextOutputExpiry = useMemo(() => {
    const futureExpiries = jobs
      .map((job) => Date.parse(job.output?.expires_at || ''))
      .filter((expiresAt) => Number.isFinite(expiresAt) && expiresAt > clock);
    return futureExpiries.length > 0 ? Math.min(...futureExpiries) : 0;
  }, [clock, jobs]);

  const clearOutput = useCallback(() => {
    outputRequestVersion.current += 1;
    setContentLoading(false);
    if (outputURLRef.current) URL.revokeObjectURL(outputURLRef.current);
    outputURLRef.current = '';
    setOutputPreview(null);
  }, []);

  const loadJobs = useCallback(async (silent = false) => {
    if (!selectedProject || currentProjectID.current !== selectedProject.id) return;
    const version = ++jobsRequestVersion.current;
    if (!silent) setLoading(true);
    try {
      const [nextContract, nextJobs] = await Promise.all([
        api.getMediaJobContract(selectedProject.id, selectedProject.org_id),
        api.getMediaJobs(selectedProject.id, selectedProject.org_id),
      ]);
      if (version !== jobsRequestVersion.current || currentProjectID.current !== selectedProject.id) return;
      const data = responseData<MediaJob>(nextJobs).filter(job =>
        job.scope.org_id === selectedProject.org_id && job.scope.project_id === selectedProject.id);
      setContract(nextContract as RuntimeContract);
      setJobs(data);
      setClock(Date.now());
      setSelectedID((current) => (
        data.some((job) => job.job_id === current) ? current : data[0]?.job_id || ''
      ));
      setError(null);
    } catch (loadError) {
      if (version !== jobsRequestVersion.current || currentProjectID.current !== selectedProject.id) return;
      setError(loadError instanceof ApiError
        ? { key: '任务读取失败', status: loadError.status, detail: loadError.message }
        : { key: '暂时无法读取任务。' });
      if (!silent) {
        setContract(null);
        setJobs([]);
        setSelectedID('');
      }
    } finally {
      if (version === jobsRequestVersion.current) setLoading(false);
    }
  }, [selectedProject]);

  useEffect(() => {
    let active = true;
    setProjectsLoading(true);
    api.getProjects(1, 100, { status: 'active' })
      .then((value: unknown) => {
        if (!active) return;
        const next = responseData<Project>(value);
        const readable = isOrgAdminRole(organizationRole)
          ? next
          : next.filter(project => canonicalProjectMembershipRole(project.current_user_membership_role));
        setProjects(readable);
        const queryProject = Number(new URLSearchParams(window.location.search).get('project_id'));
        setProjectID(readable.some((project) => project.id === queryProject)
          ? queryProject
          : readable[0]?.id);
      })
      .catch((loadError: unknown) => {
        if (!active) return;
        setProjects([]);
        setError(loadError instanceof ApiError
          ? { key: '项目读取失败', status: loadError.status, detail: loadError.message }
          : { key: '暂时无法读取项目。' });
      })
      .finally(() => {
        if (active) setProjectsLoading(false);
      });
    return () => {
      active = false;
      clearOutput();
    };
  }, [clearOutput, organizationRole]);

  useEffect(() => {
    clearOutput();
    setJobs([]);
    setContract(null);
    setSelectedID('');
    loadJobs();
    return () => { jobsRequestVersion.current += 1; };
  }, [clearOutput, loadJobs]);

  useEffect(() => {
    if (!nextOutputExpiry) return undefined;
    const delay = Math.min(
      Math.max(0, nextOutputExpiry - Date.now()) + 25,
      2_147_000_000,
    );
    const timer = window.setTimeout(
      () => setClock(Date.now()),
      delay,
    );
    return () => window.clearTimeout(timer);
  }, [clock, nextOutputExpiry]);

  useEffect(() => { clearOutput(); }, [clearOutput, previewTarget]);

  useEffect(() => {
    if (!selectedProject || !jobs.some((job) => job.lifecycle.execution !== 'terminal')) return undefined;
    const timer = window.setInterval(() => loadJobs(true), 4000);
    return () => window.clearInterval(timer);
  }, [jobs, loadJobs, selectedProject]);

  const cancelSelected = async () => {
    if (!selected || !selectedProject || !canCancel) return;
    setLoading(true);
    try {
      await api.cancelMediaJob(selected.job_id, selectedProject.id, selectedProject.org_id);
      await loadJobs(true);
    } catch (cancelError) {
      if (currentProjectID.current !== selectedProject.id) return;
      setError(cancelError instanceof ApiError
        ? { key: '取消失败', status: cancelError.status, detail: cancelError.message }
        : { key: '暂时无法请求取消任务。' });
    } finally {
      if (currentProjectID.current === selectedProject.id) setLoading(false);
    }
  };

  const loadOutput = async () => {
    if (!selected || !selectedProject || !outputKind || !previewTarget || !outputReadable(selected, Date.now())) return;
    clearOutput();
    const version = outputRequestVersion.current;
    const isCurrent = () => version === outputRequestVersion.current &&
      currentPreviewTarget.current === previewTarget && outputReadable(selected, Date.now());
    setError(null);
    setContentLoading(true);
    try {
      const blob = await api.getMediaJobContent(
        selected.job_id,
        selectedProject.id,
        selectedProject.org_id,
      );
      if (!isCurrent()) return;
      if (outputMediaType(blob.type) !== mediaType || blob.size !== outputSize) {
        setError({ key: '输出内容与任务记录不符，无法预览。' });
        return;
      }
      if (outputKind === 'text') {
        const text = new TextDecoder('utf-8', { fatal: true }).decode(await blob.arrayBuffer());
        if (isCurrent()) setOutputPreview({ target: previewTarget, kind: 'text', text });
        return;
      }
      const url = URL.createObjectURL(blob);
      outputURLRef.current = url;
      setOutputPreview({ target: previewTarget, kind: outputKind, url });
    } catch (contentError) {
      if (!isCurrent()) return;
      setError(contentError instanceof ApiError
        ? { key: '输出读取失败', status: contentError.status }
        : { key: '暂时无法预览任务输出。' });
    } finally {
      if (version === outputRequestVersion.current) setContentLoading(false);
    }
  };

  const columns = [
    {
      key: 'job',
      title: t("任务"),
      dataIndex: 'job_id',
      render: (value: string, record: MediaJob) => (
        <button
          type="button"
          className={`ur-media-job-link${record.job_id === selected?.job_id ? ' is-active' : ''}`}
          onClick={() => {
            clearOutput();
            setSelectedID(record.job_id);
          }}
        >
          <strong>{value.slice(0, 18)}…</strong>
          <span>{record.requested_model}</span>
        </button>
      ),
    },
    {
      key: 'execution',
      title: t("执行"),
      dataIndex: 'lifecycle',
      width: 126,
      render: (value: Lifecycle) => <Tag color={lifecycleColor(value.execution)}>{value.execution}</Tag>,
    },
    {
      key: 'outcome',
      title: t("结果"),
      dataIndex: 'lifecycle',
      width: 126,
      render: (value: Lifecycle) => <Tag color={lifecycleColor(value.provider_outcome)}>{value.provider_outcome}</Tag>,
    },
    {
      key: 'created_at',
      title: t("创建时间"),
      dataIndex: 'created_at',
      width: 170,
      render: displayTime,
    },
  ];

  return (
    <div className="ur-page ur-monitoring-workspace">
      <PageHeader
        eyebrow={t("监控与用量")}
        title={t("异步模型任务")}
        description={t("查看当前项目的异步任务、执行状态和已保留的输出。")}
        actions={(
          <Space>
            <Select
              aria-labelledby="media-jobs-project-label"
              insetLabel={t("项目")}
              insetLabelId="media-jobs-project-label"
              value={projectID}
              placeholder={t("选择项目")}
              style={{ width: 220 }}
              optionList={projects.map(projectOption)}
              onChange={(value) => {
                clearOutput();
                setProjectID(Number(value));
              }}
            />
            <Button onClick={() => loadJobs()} loading={loading}>{t("刷新")}</Button>
          </Space>
        )}
      />

      {error && <Banner type="danger" description={`${t(error.key)}${error.status ? ` (${error.status})` : ''}${error.detail ? `: ${error.detail}` : ''}`} closeIcon={null} />}
      {contract && !contract.runtime_enabled && (
        <Banner
          type="warning"
          description={t("当前部署未启用异步任务运行时。")}
          closeIcon={null}
        />
      )}
      {contract?.runtime_enabled && !contract.admission_enabled && (
        <Banner
          type="warning"
          description={t("新任务受理已暂停；现有任务的恢复、到期读取关闭与对象清理仍继续。")}
          closeIcon={null}
        />
      )}

      <div className="ur-kpi-grid ur-media-kpis">
        <MetricTile label={t("本页任务")} value={projectsLoading || loading || !contract ? '—' : String(jobs.length)} meta={projectsLoading || loading ? t("正在读取当前范围") : t("当前项目最近 50 条")} />
        <MetricTile
          label={t("进行中")}
          value={projectsLoading || loading || !contract ? '—' : String(jobs.filter((job) => job.lifecycle.execution !== 'terminal').length)}
          meta={t("队列、租约与运行状态独立追踪")}
        />
        <MetricTile
          label={t("输出可用")}
          value={projectsLoading || loading || !contract ? '—' : String(jobs.filter((job) => outputReadable(job, clock)).length)}
          meta={t("到期后读取立即关闭")}
        />
        <MetricTile label={t("固定保留")} value={contract?.retention === 'P7D' ? t('7 天') : contract?.retention || '—'} meta={contract?.retention === 'P7D' ? t("七天后读取关闭并进入删除") : contract ? t('保留期限由运行时合同决定') : t("正在读取运行时合同")} />
      </div>

      <div className="ur-context-explorer ur-media-explorer">
        <main className="ur-explorer-panel">
          <div className="ur-panel-title">
            <div>
              <Title heading={5}>{t("任务队列")}</Title>
              <Text type="tertiary">{t("只展示当前项目范围；Prompt、凭据和对象定位符不会返回。")}</Text>
            </div>
          </div>
          {projectsLoading ? (
            <EmptyState title={t("正在读取项目范围")} description={t("正在确认当前账号可读取的项目，请稍候。")} />
          ) : projects.length === 0 ? (
            <EmptyState title={t("没有可见项目")} description={t("当前账号没有可读取的项目范围。")} />
          ) : loading && jobs.length === 0 ? (
            <EmptyState title={t("正在读取异步模型任务")} description={t("正在读取当前项目的任务与运行时合同，请稍候。")} />
          ) : jobs.length === 0 && !loading ? (
            <EmptyState title={t("暂无异步模型任务")} description={t("通过项目 API Key 提交当前已支持的异步 Endpoint Profile 后，状态会在这里出现。")} />
          ) : (
            <Table
              rowKey="job_id"
              columns={columns}
              dataSource={jobs}
              loading={loading}
              pagination={false}
              size="small"
            />
          )}
        </main>

        <aside className="ur-explorer-panel ur-explorer-detail" aria-label={t("异步模型任务检查器")}>
          <div className="ur-panel-title">
            <div>
              <Title heading={5}>{t("任务检查器")}</Title>
              <Text type="tertiary">{t("状态轴、输出保留与计费事实")}</Text>
            </div>
            {selected && (
              <Button
                type="danger"
                theme="light"
                disabled={!canCancel}
                loading={loading}
                onClick={cancelSelected}
              >

                {t("请求取消")}
              </Button>
            )}
          </div>
          {!selected ? (
            <EmptyState title={t("等待任务")} description={t("检查器会常驻；有任务后自动选择最新一条。")} />
          ) : (
            <>
              <Descriptions
                align="left"
                size="small"
                data={[
                  { key: t("任务 ID"), value: selected.job_id },
                  { key: t("请求 ID"), value: selected.request_id },
                  { key: t("任务类型"), value: operationLabel ? t(operationLabel) : selected.operation || '—' },
                  { key: t("请求模型"), value: selected.requested_model },
                  { key: t("路由模型"), value: selected.routing_model },
                  { key: t("供应商模型"), value: selected.mapped_model || '—' },
                  { key: t("尝试"), value: `${selected.attempt} / ${selected.max_attempts}` },
                  { key: t("请求摘要"), value: selected.request_sha256 },
                  { key: t("执行暂存"), value: selected.request_expires_at ? `${selected.execution_storage_mode || '—'} · ${selected.content_policy_ref || '—'} v${selected.content_policy_version || '—'}` : t("旧任务：原生命周期") },
                  { key: t("请求截止"), value: selected.request_expires_at ? `${displayTime(selected.request_expires_at)}${!selected.request_cleared_at && Date.parse(selected.request_expires_at) <= clock ? t(" · 已逾期，等待 worker 清理") : ''}` : t("旧任务：无固定截止") },
                  { key: t("请求密文实际清空"), value: selected.request_cleared_at ? displayTime(selected.request_cleared_at) : t("尚未确认") },
                  { key: t("终态时间"), value: displayTime(selected.terminal_at) },
                ]}
              />
              <div className="ur-media-state-grid" aria-label={t('任务生命周期')}>
                {Object.entries(selected.lifecycle).map(([axis, value]) => (
                  <div key={axis}>
                    <span>{t(({ admission: '准入', queue: '队列', lease: '租约', execution: '执行', provider_outcome: '供应商结果', cancellation: '取消状态', object: '对象状态', settlement: '结算状态' } as const)[axis as keyof Lifecycle])}</span>
                    <Tag color={lifecycleColor(value)}>{value}</Tag>
                  </div>
                ))}
              </div>

              <section className="ur-media-detail-section">
                <Title heading={6}>{t("输出")}</Title>
                {selected.output ? (
                  <>
                    <Descriptions
                      align="left"
                      size="small"
                      data={[
                        { key: t("类型"), value: selected.output.media_type },
                        { key: t("大小"), value: `${selected.output.size_bytes.toLocaleString()} bytes` },
                        { key: t("内容摘要"), value: selected.output.content_sha256 },
                        { key: t("持久化"), value: displayTime(selected.output.persisted_at) },
                        { key: t("到期"), value: displayTime(selected.output.expires_at) },
                        { key: t("清除"), value: displayTime(selected.output.purged_at) },
                      ]}
                    />
                    {previewTarget && (
                      <Button loading={contentLoading} onClick={loadOutput}>{t("鉴权查看输出")}</Button>
                    )}
                    {selectedOutputReadable && !previewSupported && (
                      <Text type="tertiary">{t("暂不支持预览此输出类型或大小。")}</Text>
                    )}
                    {preview?.kind === 'image' && (
                      <img className="ur-media-output" src={preview.url} alt={t('任务 {id} 的图像输出', { id: selected.job_id })} />
                    )}
                    {preview?.kind === 'video' && (
                      <video className="ur-media-output" controls playsInline preload="metadata" src={preview.url}
                        aria-label={t('任务 {id} 的视频输出', { id: selected.job_id })} />
                    )}
                    {preview?.kind === 'audio' && (
                      <audio className="ur-media-output" controls preload="metadata" src={preview.url}
                        aria-label={t('任务 {id} 的音频输出', { id: selected.job_id })} />
                    )}
                    {preview?.kind === 'text' && (
                      <pre className="ur-media-transcript" aria-label={t('任务 {id} 的转写文本', { id: selected.job_id })}>{preview.text}</pre>
                    )}
                  </>
                ) : <Text type="tertiary">{t("尚无持久化输出。")}</Text>}
              </section>

              <section className="ur-media-detail-section" aria-labelledby="ur-media-charge-heading">
                <Title id="ur-media-charge-heading" heading={6}>{t("计费事实")}</Title>
                {chargeFact ? (
                  <>
                    <Descriptions
                      align="left"
                      size="small"
                      data={[
                        { key: t("事实 ID"), value: chargeFact.fact_id },
                        { key: t("计价状态"), value: t(pricingStatus) },
                        ...(settledAmount === undefined ? [] : [{
                          key: t("客户扣费"),
                          value: <><MoneyText micros={settledAmount} displayInCents tone="cost" /> CNY</>,
                        }]),
                        { key: t("事实依据"), value: t(chargeFact.trigger === 'provider_terminal_success_and_output_persisted'
                          ? '供应商终态成功且输出已保存' : '事实依据未确认') },
                        { key: t("记录时间"), value: displayTime(chargeFact.recorded_at) },
                      ]}
                    />
                    {observedUnits.length > 0 ? (
                      <div className="ur-media-units" aria-label={t("已记录用量")}>
                        {observedUnits.map(unit => {
                          const display = mediaUnitLabels.get(unit.class);
                          const quantity = formatMediaQuantity(unit.quantity, locale);
                          return (
                            <div key={unit.class}>
                              <span>{t(display?.label ?? '未识别的计量项')}</span>
                              <strong>{quantity === null ? t("用量未记录") : (
                                display?.unit ? `${quantity} ${t(display.unit)}` : quantity
                              )}</strong>
                              <span>{t("计量来源：{source}", {
                                source: t(unit.authority === 'provider_reported' ? '供应商报告' : '未确认'),
                              })}</span>
                            </div>
                          );
                        })}
                      </div>
                    ) : <Text type="tertiary">{t("用量未记录")}</Text>}
                  </>
                ) : <Text type="tertiary">{t("暂无计费事实")}</Text>}
              </section>
            </>
          )}
        </aside>
      </div>
    </div>
  );
}

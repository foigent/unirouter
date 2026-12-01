import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { Modal, Toast } from '@douyinfe/semi-ui';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CanonicalModelApplication, CanonicalOperation } from '../../../api/modelDeployments';
import { setLocale } from '../../../i18n';
import ModelCapabilityQualificationPanel, { isQualifiedCapabilityID } from '../ModelCapabilityQualificationPanel';

const mocks = vi.hoisted(() => ({
  getQualification: vi.fn(),
  probeCapability: vi.fn(),
  approveCapability: vi.fn(),
}));

vi.mock('../../../api/modelDeployments', async importOriginal => {
  const actual = await importOriginal<typeof import('../../../api/modelDeployments')>();
  return {
    ...actual,
    modelDeploymentApi: {
      ...actual.modelDeploymentApi,
      getCapabilityQualification: mocks.getQualification,
      probeCapability: mocks.probeCapability,
      approveCapability: mocks.approveCapability,
    },
  };
});

const selected = {
  deployment: { id: 41, config_revision: 7 },
  connection: { id: 21, config_revision: 5 },
  public_model: {
    execution_profile_id: 'deepseek.v4-flash.api',
    execution_profile_version: '1.4.0',
  },
  credential: {
    bindings: [{ id: 91, status: 'active', state_revision: 3, fail_count: 0, eligible: true }],
  },
} as unknown as CanonicalModelApplication;

const operation = {
  operation_id: 'openai.chat_completions.v1',
  revision: 9,
  protocol_profile_id: 'protocol.deepseek-openai-chat.v4',
  protocol_profile_version: '1.0.0',
} as CanonicalOperation;

const selectedB = {
  ...selected,
  deployment: { ...selected.deployment, id: 42, config_revision: 8 },
  connection: { ...selected.connection, id: 22, config_revision: 6 },
  credential: {
    bindings: [{ id: 92, status: 'active', state_revision: 1, fail_count: 0, eligible: true }],
  },
} as unknown as CanonicalModelApplication;

const baseQualification = {
  contract_version: 'unirouter.model-capability-qualification.v1',
  deployment_id: 41,
  operation_id: 'openai.chat_completions.v1',
  capability_id: 'streaming',
  support_state: 'enabled',
  support_revision: 1,
  execution_profile_id: 'deepseek.v4-flash.api',
  execution_profile_version: '1.4.0',
  protocol_profile_id: 'protocol.deepseek-openai-chat.v4',
  protocol_profile_version: '1.0.0',
  probe_contract_id: 'unirouter.capability-probe.deepseek-chat-sse.v1',
  probe_contract_version: '2.0.0',
  probe_available: true,
  probe_availability_reason_code: 'typed_probe_available',
  state: 'not_probed',
  qualified: false,
  qualification_state: 'approval_missing',
};

describe('ModelCapabilityQualificationPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.getQualification.mockResolvedValue(baseQualification);
  });

  afterEach(async () => {
    await act(async () => {
      Modal.destroyAll();
      setLocale('zh-CN');
      await Promise.resolve();
    });
  });

  it('confirms the exact data Profile and invalidates confirmation when its digest changes', async () => {
    let confirmationConfig: any;
    const destroy = vi.fn();
    vi.spyOn(Modal, 'confirm').mockImplementation((config: any) => {
      confirmationConfig = config;
      return { destroy, update: vi.fn() } as any;
    });
    const dataOperation = {
      ...operation,
      profile_definition_digest: 'a'.repeat(64),
      execution_profile_id: 'deepseek.v4-flash.api',
      execution_profile_version: '99.0.0',
    };
    const props = { selected, operation: dataOperation, canManage: true, canApprove: true, gatewayLicensed: true, gatewayRestriction: '' };
    const panel = render(<ModelCapabilityQualificationPanel {...props} />);
    fireEvent.click(await screen.findByRole('button', { name: /运行流式能力探测/ }));
    const confirmation = render(confirmationConfig.content);
    expect(confirmation.getByText(/deepseek\.v4-flash\.api@99\.0\.0/)).toBeInTheDocument();
    expect(confirmation.queryByText(/deepseek\.v4-flash\.api@1\.4\.0/)).not.toBeInTheDocument();
    const staleConfirm = confirmationConfig.onOk;
    panel.rerender(<ModelCapabilityQualificationPanel {...props} operation={{ ...dataOperation, profile_definition_digest: 'b'.repeat(64) }} />);
    await waitFor(() => expect(destroy).toHaveBeenCalled());
    await act(async () => { await staleConfirm(); });
    expect(mocks.probeCapability).not.toHaveBeenCalled();
  });

  it('does not fall back to the stable model when a data Profile identity is incomplete', async () => {
    render(<ModelCapabilityQualificationPanel selected={selected}
      operation={{ ...operation, profile_definition_digest: 'a'.repeat(64) }}
      canManage canApprove gatewayLicensed gatewayRestriction="" />);
    expect(await screen.findByRole('button', { name: /运行流式能力探测/ })).toBeDisabled();
    expect(screen.getByText('执行合同身份不完整；请刷新后再探测或批准。')).toBeInTheDocument();
    expect(mocks.probeCapability).not.toHaveBeenCalled();
  });

  it.each([
    ['cache_read_usage', '缓存读取计量', 0],
    ['prompt_cache', 'Prompt Cache 能力', 128],
  ] as const)('renders the published %s workflow without inventing a provider identity', async (capabilityID, shortName, cachedTokens) => {
    let confirmationConfig: any;
    vi.spyOn(Modal, 'confirm').mockImplementation((config: any) => {
      confirmationConfig = config;
      return { destroy: vi.fn(), update: vi.fn() } as any;
    });
    mocks.getQualification.mockResolvedValue({
      ...baseQualification,
      capability_id: capabilityID,
      state: 'probed_awaiting_approval',
      latest_probe: {
        capability_probe_id: 505, success: true, provider_success: true, current: true,
        status_code: 200, latency_ms: 120, tested_at: '2026-09-04T01:00:00Z',
        cache_read_counter_observed: true, cached_tokens: cachedTokens,
      },
    });
    mocks.probeCapability.mockResolvedValue({ success: true, current: true });

    expect(isQualifiedCapabilityID(capabilityID)).toBe(true);
    expect(isQualifiedCapabilityID('unpublished_cache_mode')).toBe(false);
    render(<ModelCapabilityQualificationPanel
      selected={selected} operation={operation} canManage canApprove gatewayLicensed
      gatewayRestriction="" capabilityID={capabilityID}
    />);

    expect(await screen.findByText(`cache read usage: ${cachedTokens} tokens`)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: new RegExp(`运行${shortName}探测`) }));
    expect(confirmationConfig.title).toBe(`运行${shortName}探测？`);
    await act(async () => { await confirmationConfig.onOk(); });
    expect(mocks.probeCapability).toHaveBeenCalledWith(
      41, 'openai.chat_completions.v1', capabilityID, { credential_binding_id: 91 },
    );
    expect(mocks.approveCapability).not.toHaveBeenCalled();
  });

  it.each([false, undefined])('does not turn an unobserved cache counter (%s) into zero', async observed => {
    mocks.getQualification.mockResolvedValue({
      ...baseQualification, capability_id: 'cache_read_usage', state: 'probe_failed',
      qualification_state: 'probe_failed',
      latest_probe: {
        capability_probe_id: 506, success: false, provider_success: true, current: true,
        status_code: 200, latency_ms: 120, tested_at: '2026-09-04T01:00:00Z',
        cache_read_counter_observed: observed, cached_tokens: 0,
      },
    });
    render(<ModelCapabilityQualificationPanel
      selected={selected} operation={operation} canManage canApprove gatewayLicensed
      gatewayRestriction="" capabilityID="cache_read_usage"
    />);
    expect(await screen.findByText('cache read usage: not_reported')).toBeInTheDocument();
    expect(screen.queryByText('cache read usage: 0 tokens')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '批准在当前环境进入路由池' })).not.toBeInTheDocument();
  });

  it('keeps a server-declared prompt-cache miss unapproved even with an explicit zero counter', async () => {
    mocks.getQualification.mockResolvedValue({
      ...baseQualification, capability_id: 'prompt_cache', state: 'probe_failed',
      qualification_state: 'probe_failed', probe_available: false,
      latest_probe: {
        capability_probe_id: 507, success: false, provider_success: true, current: true,
        status_code: 200, latency_ms: 120, tested_at: '2026-09-04T01:00:00Z',
        cache_read_counter_observed: true, cached_tokens: 0, contract_error_code: 'cache_miss',
      },
    });
    render(<ModelCapabilityQualificationPanel
      selected={selected} operation={operation} canManage canApprove gatewayLicensed
      gatewayRestriction="" capabilityID="prompt_cache"
    />);
    expect(await screen.findByText('cache read usage: 0 tokens')).toBeInTheDocument();
    expect(screen.getByText('合同校验：cache_miss')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /运行Prompt Cache/u })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '批准在当前环境进入路由池' })).not.toBeInTheDocument();
  });

  it('keeps probe and approval separate while presenting the real-call and cost boundary', async () => {
    let confirmationConfig: any;
    vi.spyOn(Modal, 'confirm').mockImplementation((config: any) => {
      confirmationConfig = config;
      return { destroy: vi.fn(), update: vi.fn() } as any;
    });
    mocks.probeCapability.mockResolvedValue({
      capability_probe_id: 501,
      deployment_id: 41,
      operation_id: 'openai.chat_completions.v1',
      capability_id: 'streaming',
      success: true,
      provider_success: true,
      current: true,
      stale: false,
      reason_code: 'ok',
      provider_reason_code: 'ok',
      status_code: 200,
      latency_ms: 120,
      finish_reason: 'stop',
      prompt_tokens: 16,
      completion_tokens: 8,
      total_tokens: 24,
    });
    mocks.approveCapability.mockResolvedValue({
      approval_id: 601,
      capability_probe_id: 501,
      deployment_id: 41,
      operation_id: 'openai.chat_completions.v1',
      capability_id: 'streaming',
      qualified: true,
      qualification_state: 'qualified',
      evidence_ref: 'capability_approval:601',
      approved_at: '2026-08-27T01:00:00Z',
      idempotency_replay: false,
    });

    render(<ModelCapabilityQualificationPanel
      selected={selected}
      operation={operation}
      canManage
      canApprove
      gatewayLicensed
      gatewayRestriction=""
    />);

    const probeButton = await screen.findByRole('button', { name: /运行流式能力探测（供应商请求上限未知）/u });
    fireEvent.click(probeButton);
    expect(confirmationConfig.title).toBe('运行流式能力探测？');
    expect(confirmationConfig.okText).toBe('运行流式能力探测（供应商请求上限未知）');
    const content = render(confirmationConfig.content);
    expect(content.getByText('供应商请求上限未知。实际发出的请求计入测试调用上限。')).toBeInTheDocument();
    expect(content.getByText('供应商成本当前不可得；这不表示费用为 ¥0。')).toBeInTheDocument();
    expect(content.getByText('Connection #21@5 · Deployment #41@7')).toBeInTheDocument();
    expect(content.getByText('openai.chat_completions.v1@9 · deepseek.v4-flash.api@1.4.0 · protocol.deepseek-openai-chat.v4@1.0.0')).toBeInTheDocument();
    await act(async () => { await confirmationConfig.onOk(); });
    await waitFor(() => expect(mocks.probeCapability).toHaveBeenCalledWith(
      41, 'openai.chat_completions.v1', 'streaming', { credential_binding_id: 91 },
    ));
    expect(mocks.probeCapability).toHaveBeenCalledTimes(1);
    expect(mocks.approveCapability).not.toHaveBeenCalled();
  });

  it.each([
    ['zh-CN', 'function_tools', 'native-client-tool-continuation', '1.0.0', 2, '最多 2 次供应商请求', '第一轮获取工具调用。通过校验后，第二轮回传测试工具结果。'],
    ['en-US', 'function_tools', 'native-client-tool-continuation', '1.0.0', 2, 'Up to 2 provider requests', 'The first request obtains the tool call. After validation, the second returns the test tool result.'],
    ['zh-CN', 'vision', 'native-inline-jpeg', '1.0.0', 1, '最多 1 次供应商请求', null],
    ['en-US', 'vision', 'chat-inline-jpeg', '1.0.0', 1, 'Up to 1 provider request', null],
    ['en-US', 'function_tools', 'native-client-tool-continuation', '1.0.0', undefined, 'Provider request limit unknown', 'The first request obtains the tool call. After validation, the second returns the test tool result.'],
    ['en-US', 'function_tools', 'native-client-tool-continuation', '1.0.1', 3, 'Up to 3 provider requests', null],
  ] as const)('shows the %s request limit for %s / %s@%s with planned count %s', async (locale, capabilityID, contract, version, plannedCount, limit, continuation) => {
    setLocale(locale);
    const confirm = vi.spyOn(Modal, 'confirm').mockReturnValue({ destroy: vi.fn(), update: vi.fn() } as any);
    mocks.getQualification.mockResolvedValue({
      ...baseQualification,
      capability_id: capabilityID,
      probe_contract_id: `unirouter.capability-probe.${contract}.v1`,
      probe_contract_version: version,
      ...(plannedCount === undefined ? {} : { planned_provider_requests: plannedCount }),
    });
    render(<ModelCapabilityQualificationPanel selected={selected} operation={operation}
      canManage canApprove gatewayLicensed gatewayRestriction="" capabilityID={capabilityID} />);

    fireEvent.click(await screen.findByRole('button', { name: name => name.includes(limit) }));
    const config = confirm.mock.calls[0][0];
    expect(config.okText).toContain(limit);
    const content = render(<>{config.content}<button type="button" onClick={config.onOk}>{config.okText}</button></>);
    expect(content.getByText(text => text.startsWith(limit))).toBeInTheDocument();
    if (continuation) {
      expect(content.getByText(continuation)).toBeInTheDocument();
    } else {
      expect(content.queryByText(/第二轮回传|the second returns/)).not.toBeInTheDocument();
    }
    expect(mocks.probeCapability).not.toHaveBeenCalled();
    if (capabilityID === 'vision') {
      mocks.probeCapability.mockResolvedValueOnce({ success: true, current: true });
      await act(async () => { fireEvent.click(content.getByRole('button', { name: config.okText })); });
      expect(mocks.probeCapability).toHaveBeenCalledTimes(1);
      expect(mocks.probeCapability).toHaveBeenCalledWith(41, operation.operation_id, 'vision', { credential_binding_id: 91 });
    }
    confirm.mockRestore();
  });

  it('shows the bounded contract failure category without exposing provider response content', async () => {
    mocks.getQualification.mockResolvedValue({
      ...baseQualification,
      state: 'probe_failed',
      qualification_state: 'probe_failed',
      latest_probe: {
        capability_probe_id: 502,
        success: false,
        provider_success: true,
        current: true,
        status_code: 200,
        latency_ms: 984,
        error_summary: 'provider_stream_contract_invalid',
        contract_error_code: 'json_unknown_field',
        diagnostic_member: 'provider_extension',
        tested_at: '2026-08-27T01:00:00Z',
      },
    });

    render(<ModelCapabilityQualificationPanel
      selected={selected}
      operation={operation}
      canManage
      canApprove
      gatewayLicensed
      gatewayRestriction=""
    />);

    expect(await screen.findByText('合同校验：json_unknown_field（成员：provider_extension）')).toBeInTheDocument();
    expect(screen.getByText('provider_stream_contract_invalid')).toBeInTheDocument();
  });

  it.each([
    ['model_identity', 'mismatch', '响应模型身份与绑定不一致'],
    ['sse', 'unsupported_field', 'SSE 包含未支持字段'],
    ['read', 'read_error', '阶段：read；原因：read_error'],
  ] as const)('shows the safe %s/%s diagnostic in POST and GET', async (stage, member, label) => {
    let confirmationConfig: any;
    vi.spyOn(Modal, 'confirm').mockImplementation((config: any) => {
      confirmationConfig = config;
      return { destroy: vi.fn(), update: vi.fn() } as any;
    });
    const toast = vi.spyOn(Toast, 'error').mockImplementation(() => '' as any);
    mocks.getQualification.mockResolvedValue({
      ...baseQualification, state: 'probe_failed', qualification_state: 'probe_failed',
      latest_probe: {
        capability_probe_id: 509, success: false, provider_success: true, current: true,
        status_code: 200, latency_ms: 120, tested_at: '2026-10-08T01:00:00Z',
        contract_error_code: 'stream', diagnostic_stage: stage, diagnostic_member: member,
      },
    });
    mocks.probeCapability.mockResolvedValue({
      success: false, provider_success: true, current: true, stale: false,
      contract_error_code: 'stream', diagnostic_stage: stage, diagnostic_member: member,
    });

    render(<ModelCapabilityQualificationPanel selected={selected} operation={operation}
      canManage canApprove gatewayLicensed gatewayRestriction="" />);
    expect(await screen.findByText(`合同校验：stream（${label}）`)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /运行流式能力探测/u }));
    await act(async () => { await confirmationConfig.onOk(); });
    await waitFor(() => expect(toast).toHaveBeenCalledWith(`流式能力探测未通过：stream（${label}）`));
    toast.mockRestore();
  });

  it.each([
    ['transport', 'response_headers_timeout', '等待供应商响应头超时。', 'Timed out waiting for provider response headers.'],
    ['read', 'idle_timeout', '等待下一段流式数据超时。', 'Timed out waiting for more stream data.'],
    ...(['transport', 'read'] as const).flatMap(stage => [
      [stage, 'total_timeout', '流式探测超过总时限。', 'The streaming probe exceeded its overall time limit.'] as const,
      [stage, 'caller_canceled', '调用方取消了探测。', 'The caller canceled the probe.'] as const,
      [stage, 'caller_deadline', '探测超过了调用方设定的时限。', "The probe exceeded the caller's deadline."] as const,
    ]),
  ] as const)('explains %s/%s immediately and in persisted evidence', async (stage, member, chinese, english) => {
    const confirm = vi.spyOn(Modal, 'confirm').mockReturnValue({ destroy: vi.fn(), update: vi.fn() } as any);
    const toast = vi.spyOn(Toast, 'error').mockImplementation(() => '' as never);
    const failure = {
      capability_probe_id: 509, success: false, provider_success: stage === 'read', current: true,
      status_code: stage === 'read' ? 200 : 0, latency_ms: 15000,
      diagnostic_stage: stage, diagnostic_member: member,
      ...(stage === 'read' && { contract_error_code: 'read_or_limit' }),
    };
    mocks.getQualification.mockResolvedValue({
      ...baseQualification, state: 'probe_failed', qualification_state: 'probe_failed',
      latest_probe: { ...failure, tested_at: '2026-12-01T00:00:00Z' },
    });
    mocks.probeCapability.mockResolvedValue(failure);
    render(<ModelCapabilityQualificationPanel selected={selected} operation={operation}
      canManage canApprove gatewayLicensed gatewayRestriction="" />);
    expect(await screen.findByText(chinese)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /运行流式能力探测/u }));
    const confirmation = render(<button type="button" onClick={confirm.mock.lastCall![0].onOk}>Confirm fixture probe</button>);
    await act(async () => { fireEvent.click(confirmation.getByRole('button', { name: 'Confirm fixture probe' })); });
    confirmation.unmount();
    expect(toast).toHaveBeenLastCalledWith(`流式能力探测未通过：${chinese}`);
    act(() => setLocale('en-US'));
    expect(await screen.findByText(english)).toBeInTheDocument();
    expect(screen.queryByText(new RegExp(member))).not.toBeInTheDocument();
    confirm.mockRestore();
    toast.mockRestore();
  });

  it.each([
    ['vision_answer_format', '读图答案内容匹配，格式未满足探测要求。', 'The image answer matched, but its format did not meet the probe requirements.', 6],
    ['vision_answer_wrong_code', '读图回答中的六个数字与本次测试图的答案不符。', 'The six digits in the response did not match the expected answer for this image.', 0],
    ['vision_answer_mismatch', '读图回答未通过本次答案校验。', "The image response did not pass this probe's answer check.", undefined],
  ] as const)('explains %s on submit and in reopened evidence', async (code, chinese, english, matched) => {
    const confirm = vi.spyOn(Modal, 'confirm').mockReturnValue({ destroy: vi.fn(), update: vi.fn() } as any);
    const toast = vi.spyOn(Toast, 'error').mockImplementation(() => '' as never);
    const qualification = { ...baseQualification, capability_id: 'vision', planned_provider_requests: 1 };
    const probe = {
      capability_probe_id: 509, success: false, provider_success: true, current: true,
      status_code: 200, latency_ms: 120, contract_error_code: code, reason_code: 'provider_vision_contract_invalid',
      ...(matched !== undefined && { vision_matched_cells: matched }),
      ...(code === 'vision_answer_format' && { observed_usage: {
        prompt_tokens: 21, completion_tokens: 0, total_tokens: 21, source: 'upstream', authority: 'provider_reported',
      } }),
      content: 'fixture-raw-answer-must-remain-hidden',
    };
    mocks.getQualification.mockResolvedValueOnce(qualification).mockResolvedValue({
      ...qualification, state: 'probe_failed', qualification_state: 'probe_failed',
      latest_probe: { ...probe, tested_at: '2026-11-30T00:00:00Z' },
    });
    mocks.probeCapability.mockResolvedValue(probe);
    const panel = <ModelCapabilityQualificationPanel selected={selected} operation={operation}
      canManage canApprove gatewayLicensed gatewayRestriction="" capabilityID="vision" />;
    const mounted = render(panel);
    fireEvent.click(await screen.findByRole('button', { name: /运行.*探测/ }));
    const confirmation = render(<button type="button" onClick={confirm.mock.lastCall![0].onOk}>Confirm fixture probe</button>);
    await act(async () => { fireEvent.click(confirmation.getByRole('button', { name: 'Confirm fixture probe' })); });
    confirmation.unmount();
    expect(toast.mock.lastCall?.[0]).toContain(chinese);
    expect(await screen.findByText(chinese)).toBeInTheDocument();
    if (matched === undefined) {
      expect(toast.mock.lastCall?.[0]).not.toContain('读图匹配');
      expect(screen.queryByText(/读图匹配/)).not.toBeInTheDocument();
    } else {
      const label = `读图匹配 ${matched}/6 格`;
      expect(toast.mock.lastCall?.[0]).toContain(label);
      expect(screen.getByText(label)).toBeInTheDocument();
    }
    mounted.unmount();
    setLocale('en-US');
    render(panel);
    expect(await screen.findByText(english)).toBeInTheDocument();
    if (matched === undefined) {
      expect(screen.queryByText(/Image cells matched/)).not.toBeInTheDocument();
    } else {
      expect(screen.getByText(`Image cells matched: ${matched}/6`)).toBeInTheDocument();
    }
    if (code === 'vision_answer_format') {
      expect(screen.getByText('Provider-reported tokens · 21 input · 0 output · 21 total')).toBeInTheDocument();
    } else {
      expect(screen.queryByText(/Provider-reported tokens/)).not.toBeInTheDocument();
    }
    expect(screen.queryByText(/fixture-raw-answer/)).not.toBeInTheDocument();
    expect(mocks.probeCapability).toHaveBeenCalledTimes(1);
    confirm.mockRestore();
    toast.mockRestore();
  });

  it('explains probe-contract staleness as revalidation rather than provider regression', async () => {
    mocks.getQualification.mockResolvedValue({
      ...baseQualification,
      capability_id: 'tools',
      probe_contract_id: 'unirouter.capability-probe.deepseek-chat-function-tools.v1',
      probe_contract_version: '2.0.0',
      state: 'probe_stale',
      qualification_state: 'probe_contract_stale',
      latest_probe: {
        capability_probe_id: 500,
        success: true,
        provider_success: true,
        current: false,
        status_code: 200,
        latency_ms: 200,
        tested_at: '2026-08-27T01:00:00Z',
      },
    });

    render(<ModelCapabilityQualificationPanel
      selected={selected}
      operation={operation}
      canManage
      canApprove
      gatewayLicensed
      gatewayRestriction=""
      capabilityID="tools"
    />);

    expect(await screen.findByText(/探测合同已升级/u)).toBeInTheDocument();
    expect(screen.queryByText(/供应商.*不支持/u)).not.toBeInTheDocument();
  });

  it('uses the same two-stage workflow for typed reasoning without exposing reasoning text', async () => {
    let confirmationConfig: any;
    vi.spyOn(Modal, 'confirm').mockImplementation((config: any) => {
      confirmationConfig = config;
      return { destroy: vi.fn(), update: vi.fn() } as any;
    });
    mocks.getQualification.mockResolvedValue({
      ...baseQualification,
      capability_id: 'reasoning',
      probe_contract_id: 'unirouter.capability-probe.deepseek-chat-reasoning.v1',
      probe_contract_version: '1.0.0',
      state: 'probed_awaiting_approval',
      latest_probe: {
        capability_probe_id: 503,
        success: true,
        provider_success: true,
        current: true,
        status_code: 200,
        latency_ms: 640,
        finish_reason: 'stop',
        prompt_tokens: 12,
        completion_tokens: 7,
        total_tokens: 19,
        reasoning_observed: true,
        tested_at: '2026-08-27T01:00:00Z',
      },
    });
    mocks.probeCapability.mockResolvedValue({
      capability_probe_id: 504,
      deployment_id: 41,
      operation_id: 'openai.chat_completions.v1',
      capability_id: 'reasoning',
      success: true,
      provider_success: true,
      current: true,
      stale: false,
      reason_code: 'ok',
      provider_reason_code: 'ok',
      status_code: 200,
      latency_ms: 610,
      reasoning_observed: true,
    });

    render(<ModelCapabilityQualificationPanel
      selected={selected}
      operation={operation}
      canManage
      canApprove
      gatewayLicensed
      gatewayRestriction=""
      capabilityID="reasoning"
    />);

    expect(await screen.findByText('reasoning evidence: observed')).toBeInTheDocument();
    expect(screen.queryByText(/private reasoning/iu)).not.toBeInTheDocument();
    const probeButton = screen.getByRole('button', { name: /运行思考模式能力探测（供应商请求上限未知）/u });
    fireEvent.click(probeButton);
    expect(confirmationConfig.title).toBe('运行思考模式能力探测？');
    const content = render(confirmationConfig.content);
    expect(content.getByText(/不会保存私有思维文本/u)).toBeInTheDocument();
    await act(async () => { await confirmationConfig.onOk(); });
    await waitFor(() => expect(mocks.probeCapability).toHaveBeenCalledWith(
      41, 'openai.chat_completions.v1', 'reasoning', { credential_binding_id: 91 },
    ));
  });

  it('ignores a late qualification response after the exact target changes', async () => {
    let resolveA: (value: typeof baseQualification) => void = () => undefined;
    const delayedA = new Promise<typeof baseQualification>(resolve => { resolveA = resolve; });
    mocks.getQualification.mockImplementation((deploymentID: number) => {
      if (deploymentID === 41) return delayedA;
      return Promise.resolve({
        ...baseQualification,
        deployment_id: 42,
        state: 'approved_current',
        qualified: true,
        qualification_state: 'qualified',
        preferred_approval_id: 702,
      });
    });

    const view = render(<ModelCapabilityQualificationPanel
      selected={selected}
      operation={operation}
      canManage
      canApprove
      gatewayLicensed
      gatewayRestriction=""
    />);
    view.rerender(<ModelCapabilityQualificationPanel
      selected={selectedB}
      operation={operation}
      canManage
      canApprove
      gatewayLicensed
      gatewayRestriction=""
    />);

    expect(await screen.findByText(/approval_id=702/u)).toBeInTheDocument();
    await act(async () => { resolveA(baseQualification); });
    expect(screen.getByText(/approval_id=702/u)).toBeInTheDocument();
  });

  it('destroys an open approval confirmation and refuses its stale action after identity change', async () => {
    const destroy = vi.fn();
    let approvalConfig: any;
    vi.spyOn(Modal, 'confirm').mockImplementation((config: any) => {
      approvalConfig = config;
      return { destroy, update: vi.fn() } as any;
    });
    mocks.getQualification.mockResolvedValue({
      ...baseQualification,
      state: 'probed_awaiting_approval',
      qualification_state: 'approval_missing',
      latest_probe: {
        capability_probe_id: 501,
        success: true,
        provider_success: true,
        current: true,
        stale: false,
        reason_code: 'ok',
        provider_reason_code: 'ok',
        status_code: 200,
        latency_ms: 120,
        finish_reason: 'stop',
        prompt_tokens: 16,
        completion_tokens: 8,
        total_tokens: 24,
        tested_at: '2026-08-27T01:00:00Z',
      },
    });

    const view = render(<ModelCapabilityQualificationPanel
      selected={selected}
      operation={operation}
      canManage
      canApprove
      gatewayLicensed
      gatewayRestriction=""
    />);
    fireEvent.click(await screen.findByRole('button', { name: '批准在当前环境进入路由池' }));
    expect(approvalConfig.title).toBe('批准在当前环境进入路由池？');
    const content = render(approvalConfig.content);
    expect(content.getByText('Connection #21@5 · Deployment #41@7')).toBeInTheDocument();
    expect(content.getByText('Probe #501')).toBeInTheDocument();

    view.rerender(<ModelCapabilityQualificationPanel
      selected={selectedB}
      operation={operation}
      canManage
      canApprove
      gatewayLicensed
      gatewayRestriction=""
    />);
    await waitFor(() => expect(destroy).toHaveBeenCalled());
    await act(async () => { await approvalConfig.onOk(); });
    expect(mocks.approveCapability).not.toHaveBeenCalled();
  });
});

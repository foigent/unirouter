import { describe, it, expect, vi, beforeEach } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useLocation } from 'react-router-dom';
import { MemoryRouter } from '../../test/MemoryRouter';
import DeveloperConsolePage from '../DeveloperConsolePage';
import { useAuthStore } from '../../store/auth';
import { setLocale } from '../../i18n';
import type { LicenseAccess } from '../../navigation';
import { pasteValue } from '../../test/user';

const mockGetProjects = vi.fn();
const mockGetKeys = vi.fn();
const mockGetModelCatalog = vi.fn();
const mockGetLogs = vi.fn();
const mockGetLogDetail = vi.fn();
const mockGetUsageAnalytics = vi.fn();
const mockCreateKey = vi.fn();
const mockDisableKey = vi.fn();

vi.mock('../../api/requestLogs', () => ({
  requestLogsApi: {
    getLogs: (...args: any[]) => mockGetLogs(...args),
    getLogDetail: (...args: any[]) => mockGetLogDetail(...args),
  },
}));
vi.mock('../../api/client', () => ({
  api: {
    getProjects: (...args: any[]) => mockGetProjects(...args),
    getKeys: (...args: any[]) => mockGetKeys(...args),
    getModelCatalog: (...args: any[]) => mockGetModelCatalog(...args),
    getUsageAnalytics: (...args: any[]) => mockGetUsageAnalytics(...args),
    createKey: (...args: any[]) => mockCreateKey(...args),
    disableKey: (...args: any[]) => mockDisableKey(...args),
  },
}));

const PROJECTS = {
  data: [
    { id: 7, org_id: 1, name: 'Core Project', slug: 'core', status: 'active', key_count: 1, current_user_membership_role: 'project_user' },
  ],
  total: 1,
};

const KEYS = {
  data: [
    { id: 11, project_id: 7, name: 'frontend', key_prefix: 'sk-test', status: 'active', allowed_models: 'company-chat', allowed_ips: '', rpm_limit: 60, rps_limit: 10, qps_limit: 10, created_at: '2026-07-02T10:00:00Z' },
  ],
  total: 1,
};

const MODELS = {
  data: [
    { id: 21, model_name: 'gpt-4o', request_model: 'company-chat', display_name: 'Company Chat', provider_family: 'openai', lifecycle: 'deprecated', aliases: 'company-chat', context_length: 128000, capability_tags: 'chat,vision', data_residency: 'us', migration_recommendation: 'Migrate to gpt-4.1-mini' },
  ],
  total: 1,
};

const LOGS = {
  data: [
    { id: 31, project_id: 7, request_id: 'req-001', model: 'company-chat', provider: 'openai', channel: 'primary', prompt_tokens: 10, completion_tokens: 5, total_tokens: 15, cost_micros: '30000', status_code: 200, latency_ms: 320, usage_source: 'api', created_at: '2026-07-02T10:00:00Z' },
  ],
  total: 1,
};
const UNPRICED_VERSION = `uo1_${'a'.repeat(64)}`;

const USAGE_ANALYTICS = {
  summary: {
    total_requests: 12,
    success_requests: 11,
    failed_requests: 1,
    total_tokens: 3456,
    cost_micros: '780000',
    avg_latency_ms: 240,
    estimated_ratio: 0,
  },
  data: [
    { key: 'company-chat', total_requests: 12, success_requests: 11, failed_requests: 1, total_tokens: 3456, cost_micros: '780000', avg_latency_ms: 240, estimated_ratio: 0 },
  ],
};

const DENIED_FEATURES: LicenseAccess['features'] = {
  gateway: false,
  agent_capabilities: false,
  oidc: false,
  guardrails: false,
  notifications: false,
  model_governance: false,
  data_exchange: false,
};

function accessWith(
  enabled: Array<keyof LicenseAccess['features']>,
  status: LicenseAccess['status'] = 'active',
  enforceable = true,
): LicenseAccess {
  const coreManagement = enforceable
    ? { guardrails: true, notifications: true, model_governance: true }
    : {};
  return {
    status,
    enforceable,
    features: { ...DENIED_FEATURES, ...coreManagement, ...Object.fromEntries(enabled.map(feature => [feature, true])) },
  };
}

function setupMocks() {
  mockGetProjects.mockResolvedValue(PROJECTS);
  mockGetKeys.mockResolvedValue(KEYS);
  mockGetModelCatalog.mockResolvedValue(MODELS);
  mockGetLogs.mockImplementation((_page: number, _pageSize: number, filters?: { request_id?: string }) => {
    if (filters?.request_id) return Promise.resolve({ data: [{ id: 31 }], total: 1 });
    return Promise.resolve(LOGS);
  });
  mockGetLogDetail.mockResolvedValue(LOGS.data[0]);
  mockGetUsageAnalytics.mockResolvedValue(USAGE_ANALYTICS);
  mockCreateKey.mockResolvedValue({ id: 41, key: 'sk-created-secret', key_prefix: 'sk-created', project_id: 7 });
  mockDisableKey.mockResolvedValue({ message: 'disabled' });
}

function renderPage(role = 'developer', licenseAccess?: LicenseAccess | null) {
  PROJECTS.data[0].current_user_membership_role = role === 'project_admin'
    ? 'project_admin'
    : role === 'viewer' || role === 'project_viewer'
      ? 'project_viewer'
      : 'project_user';
  useAuthStore.setState({
    token: 'token',
    isAuthenticated: true,
    user: { id: 5, username: 'dev', role, organization_role: 'member', org_id: 1, license_access: licenseAccess },
    profileLoading: false,
  });
  return render(
    <MemoryRouter initialEntries={['/developer']}>
      <DeveloperConsolePage />
      <LocationProbe />
    </MemoryRouter>,
  );
}

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="location">{location.pathname}{location.search}</div>;
}

async function chooseWorkbenchOption(label: string, option: RegExp) {
  const user = userEvent.setup({ skipHover: true });
  const combobox = screen.getByRole('combobox', { name: label });
  await chooseWorkbenchControl(user, combobox, option, label);
}

async function chooseWorkbenchControl(user: ReturnType<typeof userEvent.setup>, combobox: HTMLElement, option: RegExp, label = 'workbench control') {
  await user.click(combobox);
  await waitFor(() => expect(combobox).toHaveAttribute('aria-expanded', 'true'));
  const controlledID = combobox.getAttribute('aria-controls');
  if (!controlledID) throw new Error(`missing controlled options for ${label}`);
  const currentChoice = () => {
    const lists = Array.from(document.querySelectorAll<HTMLElement>('[id]'))
      .filter(node => node.id === controlledID);
    for (const list of lists.reverse()) {
      const choice = within(list).queryAllByRole('option').find(node => option.test(node.textContent || ''));
      if (choice) return choice;
    }
    return undefined;
  };
  await waitFor(() => expect(currentChoice()).toBeTruthy());
  const choice = currentChoice();
  if (!choice) throw new Error(`missing option for ${label}`);
  const popup = choice.closest('[role="dialog"]');
  expect(popup).toBeTruthy();
  // As in ModelEndpointsPage tests, jsdom must supply CSS animation completion.
  // Wait for the positioned popup so a pre-positioning option is not clicked.
  await waitFor(() => expect(popup).toHaveClass('semi-tooltip-animation-show'));
  fireEvent.animationEnd(popup as Element);
  await user.click(choice);
  await waitFor(() => expect(popup).toHaveClass('semi-tooltip-animation-hide'));
  fireEvent.animationEnd(popup as Element);
  await waitFor(() => expect(combobox).toHaveTextContent(option));
}

describe('DeveloperConsolePage', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    setLocale('zh-CN');
    setupMocks();
  });

  it('localizes missing TPM and keeps an unpriced request separate from the charge aggregate', async () => {
    setLocale('en-US');
    const unpriced = { ...LOGS.data[0], cost_micros: '0', pricing_version: UNPRICED_VERSION };
    const invalidVersion = { ...unpriced, id: 32, request_id: 'req-invalid-version', pricing_version: 'uo1_incomplete' };
    const configured = { ...invalidVersion, id: 33, request_id: 'req-configured-zero', pricing_version: 'configured-version' };
    const malformedAmount = { ...configured, id: 34, request_id: 'req-malformed-charge', cost_micros: 'bad' };
    const subCent = { ...configured, id: 35, request_id: 'req-sub-cent', cost_micros: '1200' };
    mockGetLogs.mockImplementation((_page, _size, filters) => Promise.resolve({
      data: filters?.request_id ? [unpriced] : [unpriced, invalidVersion, configured, malformedAmount, subCent], total: 5,
    }));
    mockGetLogDetail.mockResolvedValue(unpriced);
    mockGetUsageAnalytics.mockResolvedValue({
      ...USAGE_ANALYTICS,
      summary: { ...USAGE_ANALYTICS.summary, cost_micros: '0' },
      data: [{ ...USAGE_ANALYTICS.data[0], cost_micros: '0' }],
    });

    renderPage();
    expect(await screen.findByText('RPM 60 / RPS 10 / TPM Not configured')).toBeVisible();
    const recent = screen.getByText('Recent calls').closest('section')!;
    expect(within(recent).getAllByText('¥0.00')).toHaveLength(3);
    expect(within(recent).getByText('Less than ¥0.01')).toBeVisible();
    expect(within(recent).getAllByText('Unpriced · Cost observation')).toHaveLength(1);
    expect(within(recent).getByText('Charge amount unavailable')).toBeVisible();
    const myUsage = screen.getByText('My model usage').closest('section')!;
    expect(within(myUsage).getByText('Recorded charges')).toBeVisible();
    expect(within(myUsage).getByText('¥0.00')).toBeVisible();
    expect(within(myUsage).queryByText('Unpriced · Cost observation')).toBeNull();

    const lookup = screen.getByText('Find a request').closest('section')!;
    fireEvent.change(within(lookup).getByPlaceholderText('req-...'), { target: { value: unpriced.request_id } });
    await userEvent.click(within(lookup).getByRole('button', { name: /Query$/ }));
    expect(await within(lookup).findByText('Unpriced · Cost observation')).toBeVisible();
  });

  it('shows the recent-call total as unavailable when a charge amount is blank', async () => {
    mockGetUsageAnalytics.mockRejectedValue(new Error('summary unavailable'));
    mockGetLogs.mockResolvedValue({
      data: [...LOGS.data, { ...LOGS.data[0], id: 32, request_id: 'req-blank-charge', cost_micros: ' ' }],
      total: 2,
    });

    renderPage();
    await screen.findByText('个人用量加载失败');
    const metrics = screen.getByText('已记录扣费', { selector: '.ur-metric-label' }).closest<HTMLElement>('.ur-metric')!;
    expect(within(metrics).getByText('扣费金额不可用')).toBeVisible();
    expect(within(metrics).queryByText('¥0.03')).toBeNull();
  });

  it.each([
    ['pending_local_delivery', undefined, UNPRICED_VERSION, '0', '扣费待确认', true],
    [undefined, 'delivery_prepared', undefined, '0', '扣费待确认', false],
    [undefined, 'settlement_pending_recovery', undefined, '0', '扣费待确认', false],
    [undefined, 'cancellation_failed_no_billable_output', undefined, '0', '扣费待确认', false],
    [undefined, undefined, 'uo1_short', '0', '¥0.00', false],
    [undefined, 'settled', UNPRICED_VERSION, '0', '¥0.00', true],
    [undefined, 'settled', undefined, '1200', '低于 ¥0.01', false],
    [undefined, 'settled', undefined, '-9999', '负向金额不足 ¥0.01', false],
    [undefined, 'settled_partial_stream', undefined, '90071992547409931234', '¥90071992547409.93', false],
    [undefined, undefined, undefined, undefined, '扣费金额不可用', false],
    [undefined, undefined, undefined, '1.25', '扣费金额不可用', false],
  ])('represents debugger charges from response evidence (%s, %s, %s, %s)', async (finality, billingStatus, version, micros, expected, unpriced) => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      choices: [{ message: { content: 'synthetic result' }, finish_reason: 'stop' }],
      _uniroute: {
        cost: { charge_finality: finality, charged_cost_micros: micros },
        billing_status: billingStatus,
        provider_prompt_cache: { pricing_version: version },
      },
    })));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      fireEvent.click(screen.getByRole('button', { name: /运行$/ }));
      const result = (await screen.findByText('synthetic result')).closest('.ur-playground-result')!;
      expect(within(result as HTMLElement).getByText(expected)).toBeVisible();
      expect(Boolean(within(result as HTMLElement).queryByText('未定价 · 成本观察'))).toBe(unpriced);
      if (expected === '扣费待确认') expect(within(result as HTMLElement).queryByText('¥0.00')).toBeNull();
      if (billingStatus === 'settled_partial_stream') expect(within(result as HTMLElement).getByText('流式响应部分交付')).toBeVisible();
    } finally {
      fetchMock.mockRestore();
    }
  });

  it('sends explicit bounded text parameters only when selected in the UI', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      id: 'chatcmpl-ui-bounded', choices: [{ message: { role: 'assistant', content: 'OK' }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 10, completion_tokens: 1, total_tokens: 11, prompt_cache_hit_tokens: 4 },
    }), { status: 200 }));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      fireEvent.change(screen.getByLabelText('max_tokens（可选）'), { target: { value: '128' } });
      await chooseWorkbenchOption('reasoning_effort（可选）', /^low$/);
      await userEvent.click(screen.getByRole('button', { name: /运行$/ }));
      await screen.findByText('OK');
      const [path, init] = fetchMock.mock.calls[0];
      expect(path).toBe('/v1/chat/completions');
      expect(JSON.parse(String(init?.body))).toEqual({
        model: 'company-chat', stream: false,
        messages: [{ role: 'user', content: '请用一句话返回当前项目的健康检查结果。' }],
        max_tokens: 128, reasoning_effort: 'low',
      });
      expect(screen.getByText(/"prompt_cache_hit_tokens": 4/)).toBeTruthy();
    } finally {
      fetchMock.mockRestore();
    }
  });

  it('never sends disabled thinking together with reasoning_effort', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      choices: [{ message: { role: 'assistant', content: 'OK' }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 },
    }), { status: 200 }));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      await chooseWorkbenchOption('thinking.type（可选）', /disabled/);
      await chooseWorkbenchOption('reasoning_effort（可选）', /^low$/);
      await userEvent.click(screen.getByRole('button', { name: /运行$/ }));
      await screen.findByText('OK');
      const payload = JSON.parse(String(fetchMock.mock.calls[0][1]?.body));
      expect(payload).toMatchObject({ reasoning_effort: 'low' });
      expect(payload).not.toHaveProperty('thinking');

      await chooseWorkbenchOption('thinking.type（可选）', /disabled/);
      await userEvent.click(screen.getByRole('button', { name: /运行$/ }));
      await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
      const secondPayload = JSON.parse(String(fetchMock.mock.calls[1][1]?.body));
      expect(secondPayload).toMatchObject({ thinking: { type: 'disabled' } });
      expect(secondPayload).not.toHaveProperty('reasoning_effort');
    } finally {
      fetchMock.mockRestore();
    }
  });

  it.each([
    { choice: 'Provider default', expected: undefined },
    { choice: 'auto', expected: 'auto' },
    { choice: 'required', expected: 'required' },
    { choice: 'named', expected: { type: 'function', function: { name: 'unirouter_ui_echo' } } },
  ])('sends the fixed function-tool $choice scenario without guessing provider semantics', async ({ choice, expected }) => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      id: 'chatcmpl-ui-tool',
      choices: [{
        message: {
          role: 'assistant', content: null,
          tool_calls: [{ id: 'call_1', type: 'function', function: { name: 'unirouter_ui_echo', arguments: '{"value":"OK"}' } }],
        },
        finish_reason: 'tool_calls',
      }],
      usage: { prompt_tokens: 20, completion_tokens: 9, total_tokens: 29 },
    }), { status: 200 }));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      await chooseWorkbenchOption('能力场景', new RegExp(`Function Tool · ${choice}$`));
      await userEvent.click(screen.getByRole('button', { name: /运行$/ }));
      await screen.findByText(/unirouter_ui_echo/u);
      const payload = JSON.parse(String(fetchMock.mock.calls[0][1]?.body));
      expect(payload.stream).toBe(false);
      if (expected === undefined) {
        expect(payload).not.toHaveProperty('tool_choice');
        expect(screen.getByText(/仅发送 tools，不发送 tool_choice/)).toBeTruthy();
      } else {
        expect(payload.tool_choice).toEqual(expected);
      }
      expect(payload.tools).toHaveLength(1);
      expect(payload.tools[0].function.name).toBe('unirouter_ui_echo');
      expect(payload).not.toHaveProperty('response_format');
      expect(payload).not.toHaveProperty('thinking');
    } finally {
      fetchMock.mockRestore();
    }
  });

  it('sends the typed JSON Object scenario without arbitrary schema fields', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      id: 'chatcmpl-ui-json',
      choices: [{ message: { role: 'assistant', content: '{"status":"OK"}' }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 15, completion_tokens: 5, total_tokens: 20 },
    }), { status: 200 }));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      await chooseWorkbenchOption('能力场景', /JSON Object/);
      await userEvent.click(screen.getByRole('button', { name: /运行$/ }));
      await screen.findByText('{"status":"OK"}');
      const payload = JSON.parse(String(fetchMock.mock.calls[0][1]?.body));
      expect(payload.stream).toBe(false);
      expect(payload.response_format).toEqual({ type: 'json_object' });
      expect(payload).not.toHaveProperty('tools');
      expect(payload).not.toHaveProperty('tool_choice');
    } finally {
      fetchMock.mockRestore();
    }
  });

  it.each([
    ['settled', '1200', '低于 ¥0.01'],
    ['settlement_pending_recovery', '0', '扣费待确认'],
  ])('shows usage from a %s stream without fabricating a charge', async (billingStatus, micros, expected) => {
    const encoder = new TextEncoder();
    const body = new ReadableStream({
      start(controller) {
        controller.enqueue(encoder.encode([
          'data: {"choices":[{"delta":{"content":"STREAM"},"finish_reason":null}]}',
          'data: {"choices":[{"delta":{"content":"_OK"},"finish_reason":"stop"}]}',
          `data: ${JSON.stringify({
            choices: [],
            usage: { prompt_tokens: 10, completion_tokens: 3, total_tokens: 13 },
            _uniroute: {
              request_id: 'op-stream-ui',
              cost: { charged_cost_micros: micros },
              provider_prompt_cache: { pricing_version: billingStatus === 'settled' ? 'configured-version' : UNPRICED_VERSION },
              billing_status: billingStatus,
              usage_source: 'upstream',
            },
          })}`,
          'data: [DONE]',
          '',
        ].join('\n')));
        controller.close();
      },
    });
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(body, {
      status: 200,
      headers: { 'Content-Type': 'text/event-stream' },
    }));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      const mode = screen.getAllByRole('combobox').find(node => node.getAttribute('style')?.includes('width: 120px'));
      expect(mode).toBeTruthy();
      await chooseWorkbenchControl(userEvent.setup(), mode!, /^流式$/);
      await userEvent.click(screen.getByRole('button', { name: /运行$/ }));

      const result = (await screen.findByText('STREAM_OK')).closest<HTMLElement>('.ur-playground-result')!;
      expect(within(result).getByText(expected)).toBeVisible();
      if (billingStatus === 'settled') {
        expect(within(result).queryByText('未定价 · 成本观察')).toBeNull();
      } else {
        expect(within(result).getByText('未定价 · 成本观察')).toBeVisible();
        expect(within(result).queryByText('¥0.00')).toBeNull();
      }
      expect(screen.getByText('finish_reason：stop')).toBeTruthy();
      expect(screen.getByText('13 tokens')).toBeTruthy();
      expect(screen.getByText(/"prompt_tokens": 10/)).toBeTruthy();
      expect(screen.getByText(/"completion_tokens": 3/)).toBeTruthy();
      expect(screen.getByText(/"total_tokens": 13/)).toBeTruthy();
      expect(screen.getByText('op-stream-ui')).toBeTruthy();
    } finally {
      fetchMock.mockRestore();
    }
  });

  it('surfaces a terminal SSE error instead of reporting an empty stream', async () => {
    const encoder = new TextEncoder();
    const body = new ReadableStream({
      start(controller) {
        controller.enqueue(encoder.encode([
          'data: {"choices":[{"delta":{"content":null,"reasoning_content":"private"},"finish_reason":null}]}',
          'data: {"error":{"type":"stream_error","code":"stream_error.output_limit_exceeded","message":"Stream exceeded its explicit output limit","request_id":"op-stream-limit","billing_status":"settled_partial_stream"}}',
          '',
        ].join('\n')));
        controller.close();
      },
    });
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(body, {
      status: 200,
      headers: { 'Content-Type': 'text/event-stream' },
    }));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      const mode = screen.getAllByRole('combobox').find(node => node.getAttribute('style')?.includes('width: 120px'));
      expect(mode).toBeTruthy();
      await chooseWorkbenchControl(userEvent.setup(), mode!, /^流式$/);
      await userEvent.click(screen.getByRole('button', { name: /运行$/ }));

      expect(await screen.findByText('response_error')).toBeTruthy();
      expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body)).stream).toBe(true);
      expect(screen.getByText('HTTP 200')).toBeTruthy();
      expect(screen.getByText('op-stream-limit')).toBeTruthy();
      expect(screen.getByText('billing_status：settled_partial_stream')).toBeTruthy();
      expect(screen.getByText('流式响应部分交付')).toBeVisible();
      expect(screen.getByText(/stream_error\.output_limit_exceeded/)).toBeTruthy();
      expect(screen.queryByText('(empty stream)')).toBeNull();
    } finally {
      fetchMock.mockRestore();
    }
  });

  it('does not invent a callable model when the project catalog is empty', async () => {
    mockGetModelCatalog.mockResolvedValue({ data: [], total: 0 });
    renderPage();
    await screen.findByText('暂无已启用模型');
    expect(screen.getByRole('button', { name: /运行$/ }).hasAttribute('disabled')).toBe(true);
    expect(screen.getByRole('combobox', { name: '调试模型' }).textContent).not.toContain('company-chat');
  });

  it('uses only the stable request identity for an immutable successor', async () => {
	  mockGetModelCatalog.mockResolvedValue({
	    data: [{
	      ...MODELS.data[0],
	      model_name: 'glm-5.2',
	      request_model: 'glm-5.2',
	      aliases: 'glm-5.2,glm-secondary',
	      display_name: 'GLM-5.2',
	    }],
	    total: 1,
	  });
	  const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
	    choices: [{ message: { content: 'stable identity OK' }, finish_reason: 'stop' }],
	  }), { status: 200 }));
	  try {
	    renderPage();
	    await screen.findByText('GLM-5.2');
	    const modelSelector = screen.getByRole('combobox', { name: '调试模型' });
	    expect(modelSelector).toHaveTextContent('glm-5.2');
	    expect(document.body.textContent).not.toContain('glm-5.2-20260902');
	    expect(document.body.textContent).not.toContain('glm-secondary');
	    fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
	    await userEvent.click(screen.getByRole('button', { name: /运行$/ }));
	    await screen.findByText('stable identity OK');
	    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body)).model).toBe('glm-5.2');
	  } finally {
	    fetchMock.mockRestore();
	  }
	});

  it('requires reselection when refresh removes the selected model and clears its extension', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      choices: [{ message: { content: 'replacement OK' }, finish_reason: 'stop' }],
    }), { status: 200 }));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      await chooseWorkbenchOption('thinking.type（可选）', /disabled/);
      await chooseWorkbenchOption('reasoning_effort（可选）', /^low$/);
      await chooseWorkbenchOption('能力场景', /Function Tool · required/);
      mockGetModelCatalog.mockResolvedValue({ data: [{ ...MODELS.data[0], model_name: 'model-b', request_model: 'model-b', aliases: '', display_name: 'Replacement' }], total: 1 });
      fireEvent.click(screen.getByText('刷新'));
      await screen.findByText('Replacement');
      expect(screen.getByRole('button', { name: /运行$/ }).hasAttribute('disabled')).toBe(true);
      expect(fetchMock).not.toHaveBeenCalled();
      await chooseWorkbenchOption('调试模型', /model-b/);
      fireEvent.click(screen.getByRole('button', { name: /运行$/ }));
      await screen.findByText('replacement OK');
      const payload = JSON.parse(String(fetchMock.mock.calls[0][1]?.body));
      expect(payload.model).toBe('model-b');
      expect(payload).not.toHaveProperty('thinking');
      expect(payload).not.toHaveProperty('reasoning_effort');
      expect(payload).not.toHaveProperty('tools');
    } finally {
      fetchMock.mockRestore();
    }
  });

  it('clears provider extensions when the model is manually changed', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      choices: [{ message: { content: 'switched OK' }, finish_reason: 'stop' }],
    }), { status: 200 }));
    try {
      const access = accessWith(['gateway']);
      access.features.model_governance = false;
      renderPage('developer', access);
      await screen.findByText('Core Project');
      const modelInput = await screen.findByPlaceholderText('输入现有模型或别名');
      fireEvent.change(modelInput, { target: { value: 'model-a' } });
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      await chooseWorkbenchOption('thinking.type（可选）', /disabled/);
      await chooseWorkbenchOption('reasoning_effort（可选）', /^low$/);
      await chooseWorkbenchOption('能力场景', /Function Tool · required/);
      fireEvent.change(modelInput, { target: { value: 'model-b' } });
      fireEvent.click(screen.getByRole('button', { name: /运行$/ }));
      await screen.findByText('switched OK');
      const payload = JSON.parse(String(fetchMock.mock.calls[0][1]?.body));
      expect(payload.model).toBe('model-b');
      expect(payload).not.toHaveProperty('thinking');
      expect(payload).not.toHaveProperty('reasoning_effort');
      expect(payload).not.toHaveProperty('tools');
    } finally {
      fetchMock.mockRestore();
    }
  });

  it.each(['0', '-1', '1.5', '9007199254740992'])(
    'does not dispatch an invalid explicit output limit: %s', async value => {
      const fetchMock = vi.spyOn(globalThis, 'fetch');
      try {
        renderPage();
        await screen.findByText('Company Chat');
        fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
        fireEvent.change(screen.getByLabelText('max_tokens（可选）'), { target: { value } });
        expect(screen.getByText('max_tokens 必须是正整数。')).toBeTruthy();
        expect(screen.getByRole('button', { name: /运行$/ }).hasAttribute('disabled')).toBe(true);
        expect(fetchMock).not.toHaveBeenCalled();
      } finally {
        fetchMock.mockRestore();
      }
    },
  );

  it.each(['not json', '{}', 'null', '{"choices":[]}', '{"error":{"message":"upstream failed"}}'])(
    'reports HTTP 200 with invalid text response as a response error: %s', async body => {
      const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(body, { status: 200 }));
      try {
        renderPage();
        await screen.findByText('Company Chat');
        fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
        fireEvent.click(screen.getByRole('button', { name: /运行$/ }));
        expect(await screen.findByText('response_error')).toBeTruthy();
        expect(screen.getByText('HTTP 200')).toBeTruthy();
      } finally {
        fetchMock.mockRestore();
      }
    },
  );

  it.each([true, false])('uses the gateway response header for a refused request identity (header present: %s)', async hasHeader => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({
      error: { message: 'Synthetic shared limit exceeded', request_id: 'untrusted-body-identity' },
    }), { status: 429, headers: hasHeader ? { 'X-Request-ID': 'op-canonical-refusal' } : {} }));
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      await userEvent.click(screen.getByRole('button', { name: /运行$/ }));
      expect(await screen.findByText('HTTP 429')).toBeTruthy();
      expect(screen.getByText('Synthetic shared limit exceeded')).toBeTruthy();
      expect(screen.queryByText('untrusted-body-identity')).toBeNull();
      if (hasHeader) expect(screen.getByText('op-canonical-refusal')).toBeTruthy();
      else expect(screen.queryByText('op-canonical-refusal')).toBeNull();
    } finally {
      fetchMock.mockRestore();
    }
  });

  it('measures non-stream completion after the response body and preserves omitted parameters', async () => {
    let clock = 0;
    const nowMock = vi.spyOn(performance, 'now').mockImplementation(() => clock);
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => {
      clock = 20;
      return { status: 200, ok: true, json: async () => {
        clock = 120;
        return { id: 'chatcmpl-timing', choices: [{ message: { content: 'timing OK' }, finish_reason: 'stop' }] };
      } } as Response;
    });
    try {
      renderPage();
      await screen.findByText('Company Chat');
      fireEvent.change(screen.getByPlaceholderText('粘贴项目访问凭证'), { target: { value: 'sk-ui-fixture' } });
      fireEvent.click(screen.getByRole('button', { name: /运行$/ }));
      await screen.findByText('timing OK');
      expect(screen.getByText('客户端完整耗时 120ms')).toBeTruthy();
      expect(screen.getByText('响应头耗时 20ms')).toBeTruthy();
      const payload = JSON.parse(String(fetchMock.mock.calls[0][1]?.body));
      expect(payload).not.toHaveProperty('max_tokens');
      expect(payload).not.toHaveProperty('thinking');
      expect(payload).not.toHaveProperty('reasoning_effort');
    } finally {
      fetchMock.mockRestore();
      nowMock.mockRestore();
    }
  });

  it('distinguishes a project-list failure from an account with no assigned projects and supports retry', async () => {
    mockGetProjects.mockRejectedValueOnce(new Error('projects down'));

    renderPage();

    expect(await screen.findByText('项目列表加载失败')).toBeTruthy();
    expect(screen.queryByText('没有可访问项目')).toBeNull();
    expect(mockGetKeys).not.toHaveBeenCalled();

    fireEvent.click(screen.getByText('重新加载项目'));

    expect(await screen.findByText('Core Project')).toBeTruthy();
    await waitFor(() => expect(mockGetKeys).toHaveBeenCalledWith(1, 100, { project_id: 7 }));
  });

  it('loads project-scoped keys, approved models, and logs', async () => {
    renderPage();

    await waitFor(() => {
      expect(mockGetKeys).toHaveBeenCalledWith(1, 100, { project_id: 7 });
      expect(mockGetModelCatalog).toHaveBeenCalledWith(1, 100, { project_id: 7, routable_only: true });
      expect(mockGetLogs).toHaveBeenCalledWith(1, 20, { project_id: 7 });
      expect(mockGetUsageAnalytics).toHaveBeenCalledWith({ project_id: 7, scope: 'my', group_by: 'alias' });
    });

    expect(await screen.findByText('Core Project')).toBeTruthy();
    expect(screen.getByText('我的模型用量')).toBeTruthy();
    expect(screen.getAllByText('我的 Key 聚合').length).toBeGreaterThan(0);
    expect(screen.getAllByText('3.5K').length).toBeGreaterThan(0);
    expect(screen.getByText('Company Chat')).toBeTruthy();
    expect(screen.getByText('RPM 60 / RPS 10 / TPM 未配置')).toBeTruthy();
    expect(screen.getByText('Migrate to gpt-4.1-mini')).toBeTruthy();
    expect(screen.getByText('req-001')).toBeTruthy();
    expect(screen.getAllByText('¥0.78').length).toBeGreaterThan(0);
    expect(screen.getByText('¥0.03')).toBeTruthy();
    expect(screen.getByText('请求调试台')).toBeTruthy();
    expect(screen.getByText('常用兼容接口')).toBeTruthy();
    expect(screen.getByText('仅在项目有已启用向量模型时生成向量')).toBeTruthy();
    expect(screen.getByPlaceholderText('粘贴项目访问凭证')).toBeTruthy();
    expect(screen.getByText('创建项目访问凭证、停用本人拥有的凭证、查看已启用模型、调试调用并排查当前项目请求。')).toBeTruthy();
    const taskNav = screen.getByRole('navigation', { name: '项目工作台任务入口' });
    expect(within(taskNav).getByRole('link', { name: '概览与用量' }).getAttribute('href')).toBe('#project-usage');
    expect(within(taskNav).getByRole('link', { name: '项目凭证' }).getAttribute('href')).toBe('#project-access');
    expect(within(taskNav).getByRole('link', { name: 'API 快速接入' }).getAttribute('href')).toBe('#project-api');
    expect(within(taskNav).getByRole('link', { name: '调试与排障' }).getAttribute('href')).toBe('#project-debug');
    expect(within(taskNav).getByRole('link', { name: '已启用模型' }).getAttribute('href')).toBe('#project-models');
  });

  it('loads every server page and exposes later keys and models through client pagination', async () => {
    const firstPageKeys = Array.from({ length: 100 }, (_, index) => ({
      ...KEYS.data[0],
      id: 1000 + index,
      name: `key-${index + 1}`,
      key_prefix: `sk-page-${index + 1}`,
    }));
    const firstPageModels = Array.from({ length: 100 }, (_, index) => ({
      ...MODELS.data[0],
      id: 2000 + index,
      model_name: `model-${index + 1}`,
      display_name: `Model ${index + 1}`,
      aliases: '',
    }));

    mockGetProjects.mockImplementation((page: number) => Promise.resolve(page === 1
      ? { data: PROJECTS.data, total: 101 }
      : { data: [{ id: 8, org_id: 1, name: 'Page Two Project', slug: 'page-two', status: 'active' }], total: 101 }));
    mockGetKeys.mockImplementation((page: number) => Promise.resolve(page === 1
      ? { data: firstPageKeys, total: 101 }
      : { data: [{ ...KEYS.data[0], id: 9999, name: 'server-page-two-key', key_prefix: 'sk-last' }], total: 101 }));
    mockGetModelCatalog.mockImplementation((page: number) => Promise.resolve(page === 1
      ? { data: firstPageModels, total: 101 }
      : { data: [{ ...MODELS.data[0], id: 9999, model_name: 'server-page-two-model', display_name: 'Server Page Two Model', aliases: '' }], total: 101 }));

    renderPage();

    await waitFor(() => {
      expect(mockGetProjects).toHaveBeenCalledWith(2, 100, { status: 'active' });
      expect(mockGetKeys).toHaveBeenCalledWith(2, 100, { project_id: 7 });
      expect(mockGetModelCatalog).toHaveBeenCalledWith(2, 100, { project_id: 7, routable_only: true });
    });

    const keySurface = screen.getByText('项目访问凭证').closest('section');
    expect(keySurface).toBeTruthy();
    fireEvent.click(within(keySurface as HTMLElement).getByLabelText('Page 6'));
    expect(await within(keySurface as HTMLElement).findByText('server-page-two-key')).toBeTruthy();

    const modelSurface = screen.getByText('已启用模型', { selector: 'h5' }).closest('section');
    expect(modelSurface).toBeTruthy();
    fireEvent.click(within(modelSurface as HTMLElement).getByLabelText('Page 6'));
    expect(await within(modelSurface as HTMLElement).findByText('Server Page Two Model')).toBeTruthy();
  });

  it('looks up request detail inside the selected project', async () => {
    renderPage();

    await screen.findByText('req-001');
    fireEvent.change(screen.getByPlaceholderText('req-...'), { target: { value: 'req-001' } });
    fireEvent.click(screen.getByText('查询'));

    await waitFor(() => {
      expect(mockGetLogs).toHaveBeenCalledWith(1, 1, { project_id: 7, request_id: 'req-001' });
      expect(mockGetLogDetail).toHaveBeenCalledWith(31);
    });
    expect(screen.queryByText('路由模型')).toBeNull();
  });

  it('ignores a Request ID response from a project that has already been left', async () => {
    mockGetProjects.mockResolvedValue({
      data: [...PROJECTS.data, { ...PROJECTS.data[0], id: 8, name: 'Secondary Project', slug: 'secondary' }],
      total: 2,
    });
    let finishOldLookup: (value: typeof LOGS.data[number]) => void = () => undefined;
    mockGetLogDetail
      .mockImplementationOnce(() => new Promise(resolve => { finishOldLookup = resolve; }))
      .mockResolvedValueOnce({ ...LOGS.data[0], project_id: 8, model: 'secondary-lookup-model' });
    renderPage();
    await screen.findByText('req-001');

    fireEvent.change(screen.getByPlaceholderText('req-...'), { target: { value: 'old-request' } });
    fireEvent.click(screen.getByText('查询'));
    await waitFor(() => expect(mockGetLogDetail).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getAllByRole('combobox')[0]);
    const choices = await screen.findAllByText('Secondary Project (secondary)');
    fireEvent.click(choices[choices.length - 1]);
    await waitFor(() => expect(mockGetLogs).toHaveBeenCalledWith(1, 20, { project_id: 8 }));
    fireEvent.change(await screen.findByPlaceholderText('req-...'), { target: { value: 'new-request' } });
    fireEvent.click(screen.getByText('查询'));
    expect(await screen.findByText('secondary-lookup-model')).toBeVisible();

    await act(async () => finishOldLookup({ ...LOGS.data[0], model: 'late-original-project-model' }));
    expect(screen.queryByText('late-original-project-model')).toBeNull();
    expect(screen.getByText('secondary-lookup-model')).toBeVisible();
  });

  it.each([
    ['member', 'developer', false],
    ['member', 'project_admin', false],
    ['billing_admin', 'billing_admin', false],
    ['org_viewer', 'viewer', false],
    ['org_admin', 'org_admin', true],
    ['platform_admin', 'platform_admin', true],
    ['unknown-role', 'platform_admin', false],
  ])('keeps request and audit identities separate for %s / %s', async (organizationRole, role, showCanonical) => {
    const record = { ...LOGS.data[0], requested_model: 'glm-5.2', model: 'glm-5.2-20260903' };
    mockGetLogs.mockResolvedValue({ data: [record], total: 1 });
    mockGetLogDetail.mockResolvedValue(record);
    renderPage(role);
    act(() => useAuthStore.setState(state => ({ user: { ...state.user!, organization_role: organizationRole } })));

    await screen.findByText('req-001');
    const recent = screen.getByText('最近调用').closest('section')!;
    expect(within(recent).getByText('glm-5.2')).toBeTruthy();
    expect(within(recent).queryByText(record.model)).toBeNull();
    fireEvent.change(screen.getByPlaceholderText('req-...'), { target: { value: 'req-001' } });
    fireEvent.click(screen.getByText('查询'));
    await waitFor(() => expect(mockGetLogDetail).toHaveBeenCalledWith(31));
    await waitFor(() => expect(screen.getAllByText('glm-5.2')).toHaveLength(2));
    expect(Boolean(screen.queryByText('路由模型'))).toBe(showCanonical);
    expect(Boolean(screen.queryByText(record.model))).toBe(showCanonical);
    expect(record.model).toBe('glm-5.2-20260903');
  });

  it.each([undefined, ''])('preserves historical model names when requested_model is %s', async requestedModel => {
    const record = { ...LOGS.data[0], requested_model: requestedModel, model: 'historical-model-20260801' };
    mockGetLogs.mockResolvedValue({ data: [record], total: 1 });
    mockGetLogDetail.mockResolvedValue(record);
    renderPage();
    await screen.findByText(record.model);
    fireEvent.change(screen.getByPlaceholderText('req-...'), { target: { value: 'req-001' } });
    fireEvent.click(screen.getByText('查询'));
    await waitFor(() => expect(screen.getAllByText(record.model)).toHaveLength(2));
    expect(screen.queryByText('路由模型')).toBeNull();
  });

  it('keeps project data visible when self usage analytics fails', async () => {
    mockGetUsageAnalytics.mockRejectedValueOnce(new Error('analytics down'));

    renderPage();

    await waitFor(() => {
      expect(mockGetKeys).toHaveBeenCalledWith(1, 100, { project_id: 7 });
      expect(mockGetModelCatalog).toHaveBeenCalledWith(1, 100, { project_id: 7, routable_only: true });
      expect(mockGetLogs).toHaveBeenCalledWith(1, 20, { project_id: 7 });
      expect(mockGetUsageAnalytics).toHaveBeenCalledWith({ project_id: 7, scope: 'my', group_by: 'alias' });
    });

    expect(await screen.findByText('frontend')).toBeTruthy();
    expect(screen.getByText('Company Chat')).toBeTruthy();
    expect(screen.getByText('req-001')).toBeTruthy();
    expect(screen.getAllByText('最近 20 条合计').length).toBeGreaterThan(0);
    expect(screen.getByText('个人用量加载失败')).toBeTruthy();
    expect(screen.getByText('重新加载当前项目')).toBeTruthy();
  });

  it('clears the previous project data while switching and shows a retryable error instead of stale values', async () => {
    mockGetProjects.mockResolvedValue({
      data: [
        ...PROJECTS.data,
        { id: 8, org_id: 1, name: 'Secondary Project', slug: 'secondary', status: 'active', key_count: 0, current_user_membership_role: 'project_user' },
      ],
      total: 2,
    });

    renderPage();

    expect(await screen.findByText('req-001')).toBeTruthy();
    let rejectKeys: (reason?: unknown) => void = () => undefined;
    mockGetKeys.mockImplementationOnce(() => new Promise((_resolve, reject) => {
      rejectKeys = reject;
    }));

    fireEvent.click(screen.getAllByRole('combobox')[0]);
    const secondaryLabels = await screen.findAllByText('Secondary Project (secondary)');
    fireEvent.click(secondaryLabels[secondaryLabels.length - 1]);

    expect(await screen.findByText(
      '正在加载当前项目数据',
      undefined,
      { timeout: 5000 },
    )).toBeTruthy();
    expect(screen.queryByText('req-001')).toBeNull();
    expect(screen.queryByText('请求数')).toBeNull();
    await waitFor(() => expect(mockGetKeys).toHaveBeenCalledWith(1, 100, { project_id: 8 }));

    await act(async () => {
      rejectKeys(new Error('keys down'));
    });

    expect(await screen.findByText('项目数据加载失败')).toBeTruthy();
    expect(screen.queryByText('req-001')).toBeNull();
    expect(screen.queryByText('请求数')).toBeNull();

    fireEvent.click(screen.getByText('重新加载当前项目'));
    await waitFor(() => expect(mockGetKeys).toHaveBeenLastCalledWith(1, 100, { project_id: 8 }));
    expect(await screen.findByText('req-001')).toBeTruthy();
  });

  it('clears current values while a manual refresh is in progress', async () => {
    renderPage();

    expect(await screen.findByText('req-001')).toBeTruthy();
    let resolveKeys: (value: typeof KEYS) => void = () => undefined;
    mockGetKeys.mockImplementationOnce(() => new Promise((resolve) => {
      resolveKeys = resolve;
    }));

    fireEvent.click(screen.getByText('刷新'));

    expect(await screen.findByText(
      '正在加载当前项目数据',
      undefined,
      { timeout: 5000 },
    )).toBeTruthy();
    expect(screen.queryByText('req-001')).toBeNull();
    expect(screen.queryByText('请求数')).toBeNull();

    await act(async () => {
      resolveKeys(KEYS);
    });

    expect(await screen.findByText('req-001')).toBeTruthy();
  });

  it('creates a key for the selected project and copies the exact issued value', async () => {
    const user = userEvent.setup();
    renderPage('project_admin');

    await screen.findByText('frontend');
    await user.click(screen.getByText('创建项目凭证'));
    const nameInput = await screen.findByPlaceholderText('frontend-prod');
    await pasteValue(user, nameInput, 'dev-key');
    await user.click(screen.getByText(/^创建$/));

    await waitFor(() => {
      expect(mockCreateKey).toHaveBeenCalledWith(expect.objectContaining({
        org_id: 1,
        project_id: 7,
        name: 'dev-key',
        rps_limit: 10,
      }));
    });
    expect(await screen.findByText('sk-created-secret')).toBeTruthy();
    vi.stubGlobal('isSecureContext', true);
    try {
      await user.click(screen.getByRole('button', { name: /复制 Key$/ }));
      expect(await navigator.clipboard.readText()).toBe('sk-created-secret');
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('lets a developer stop only their own active project key', async () => {
    mockGetKeys.mockResolvedValue({
      data: [
        { ...KEYS.data[0], id: 51, name: 'owned-by-developer', owner_user_id: 5, status: 'active' },
        { ...KEYS.data[0], id: 52, name: 'owned-by-another-user', owner_user_id: 9, status: 'active' },
        { ...KEYS.data[0], id: 53, name: 'owned-but-disabled', owner_user_id: 5, status: 'disabled' },
      ],
      total: 3,
    });

    renderPage('developer');

    const ownRow = (await screen.findByText('owned-by-developer')).closest('tr');
    const otherRow = screen.getByText('owned-by-another-user').closest('tr');
    const disabledRow = screen.getByText('owned-but-disabled').closest('tr');
    expect(ownRow).toBeTruthy();
    expect(otherRow).toBeTruthy();
    expect(disabledRow).toBeTruthy();
    expect(within(ownRow as HTMLElement).getByRole('button', { name: '停用项目 Key' })).toBeTruthy();
    expect(within(otherRow as HTMLElement).queryByRole('button', { name: '停用项目 Key' })).toBeNull();
    expect(within(disabledRow as HTMLElement).queryByRole('button', { name: '停用项目 Key' })).toBeNull();
  });

  it('keeps project administrators able to stop any active key in their project', async () => {
    mockGetKeys.mockResolvedValue({
      data: [
        { ...KEYS.data[0], id: 61, name: 'project-admin-own-key', owner_user_id: 5, status: 'active' },
        { ...KEYS.data[0], id: 62, name: 'project-admin-other-key', owner_user_id: 9, status: 'active' },
      ],
      total: 2,
    });

    renderPage('project_admin');

    await screen.findByText('project-admin-own-key');
    expect(screen.getAllByRole('button', { name: '停用项目 Key' })).toHaveLength(2);
  });

  it('opens notifications only with the selected project context for project administrators', async () => {
    renderPage('project_admin');

    fireEvent.click(await screen.findByRole('button', { name: '打开当前项目通知' }));

    await waitFor(() => {
      expect(screen.getByTestId('location')).toHaveTextContent('/notifications?project_id=7');
    });
  });

  it('keeps the read-only viewer from issuing paid debug requests', async () => {
    renderPage('viewer');

    expect(await screen.findByText('Core Project')).toBeTruthy();
    expect(screen.getByText('项目空间')).toBeTruthy();
    expect(screen.getByText('查看当前项目的个人用量、已启用模型和最近调用，并按 Request ID 排查请求。')).toBeTruthy();
    expect(screen.getByText('只读查看当前项目的凭证前缀和使用范围；创建或停用请联系项目管理员。')).toBeTruthy();
    expect(screen.queryByText('创建后只显示一次完整凭证；列表仅显示前缀。')).toBeNull();
    expect(screen.queryByText('请求调试台')).toBeNull();
    expect(screen.queryByPlaceholderText('粘贴项目访问凭证')).toBeNull();
    expect(screen.queryByText('创建项目凭证')).toBeNull();
    const taskNav = screen.getByRole('navigation', { name: '项目工作台任务入口' });
    expect(within(taskNav).queryByRole('link', { name: '调试与排障' })).toBeNull();
    expect(within(taskNav).getByRole('link', { name: '概览与用量' })).toBeTruthy();
    expect(within(taskNav).getByRole('link', { name: '项目凭证' })).toBeTruthy();
    expect(within(taskNav).getByRole('link', { name: 'API 快速接入' })).toBeTruthy();
    expect(within(taskNav).getByRole('link', { name: '已启用模型' })).toBeTruthy();
  });

  it('keeps core management sections available when the signed list only licenses the gateway', async () => {
    renderPage('project_admin', accessWith(['gateway']));

    expect(await screen.findByText('frontend')).toBeTruthy();
    expect(screen.getByText('req-001')).toBeTruthy();
    expect(screen.getByText('我的模型用量')).toBeTruthy();
    expect(mockGetModelCatalog).toHaveBeenCalled();
    expect(screen.getByText('Company Chat')).toBeTruthy();
    expect(screen.queryByText('模型目录暂不可用')).toBeNull();
    expect(screen.getByRole('button', { name: '打开当前项目通知' }).hasAttribute('disabled')).toBe(false);
  });

  it('locks gateway-dependent help and debugging while preserving keys, logs, usage, and model catalog', async () => {
    renderPage('developer', accessWith(['model_governance']));

    expect(await screen.findByText('frontend')).toBeTruthy();
    expect(screen.getByText('Company Chat')).toBeTruthy();
    expect(screen.getByText('req-001')).toBeTruthy();
    expect(screen.getByText('我的模型用量')).toBeTruthy();
    expect(screen.getByText('模型接入暂不可用')).toBeTruthy();
    expect(screen.getByText('调试调用暂不可用')).toBeTruthy();
    expect(screen.getAllByText(/当前商业授权未包含「模型网关」/).length).toBeGreaterThan(0);
    expect(screen.getByText('创建项目凭证')).toBeTruthy();
    expect(screen.queryByPlaceholderText('粘贴项目访问凭证')).toBeNull();
  });

  it('keeps project notifications available without a separate signed notifications item', async () => {
    renderPage('project_admin', accessWith(['gateway']));

    expect(await screen.findByText('Core Project')).toBeTruthy();
    const notificationButton = screen.getByRole('button', { name: '打开当前项目通知' });
    expect(notificationButton.hasAttribute('disabled')).toBe(false);
    fireEvent.click(notificationButton);
    expect(screen.getByTestId('location')).toHaveTextContent('/notifications?project_id=7');
  });

  it('fail-closes every licensed section for an expired wildcard projection without hiding unrelated data', async () => {
    const allFeatures = Object.keys(DENIED_FEATURES) as Array<keyof LicenseAccess['features']>;
    renderPage('project_admin', accessWith(allFeatures, 'expired', false));

    expect(await screen.findByText('frontend')).toBeTruthy();
    expect(screen.getByText('req-001')).toBeTruthy();
    expect(screen.getByText('我的模型用量')).toBeTruthy();
    expect(mockGetModelCatalog).not.toHaveBeenCalled();
    expect(screen.getByText('模型目录暂不可用')).toBeTruthy();
    expect(screen.getByText('模型接入暂不可用')).toBeTruthy();
    expect(screen.getByText('调试调用暂不可用')).toBeTruthy();
    expect(screen.getByRole('button', { name: '项目通知（商业授权不可用）' }).hasAttribute('disabled')).toBe(true);
    expect(screen.getAllByText(/当前商业授权已过期/).length).toBeGreaterThan(0);
  });
});

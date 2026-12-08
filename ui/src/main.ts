import './styles.css';
import {
  App,
  applyDocumentTheme,
  applyHostFonts,
  applyHostStyleVariables,
} from '@modelcontextprotocol/ext-apps';

interface CatalogItem {
  key: string;
  name: string;
  unit: string;
  requiredRole?: string;
  accessible: boolean;
}

interface CatalogView {
  view: 'list';
  user: string;
  roles: string[];
  metrics: CatalogItem[];
}

interface DescriptionView {
  view: 'describe';
  key: string;
  name: string;
  description: string;
  unit: string;
  dimensions: string[];
  requiredRole?: string;
  accessible: boolean;
}

interface QueryFilter {
  service: string;
  days: number;
  groupBy: 'total' | 'service';
}

interface DataPoint {
  date: string;
  service: string;
  value: number;
}

interface SeriesView {
  view: 'series';
  user: string;
  key: string;
  name: string;
  unit: string;
  requiredRole?: string;
  filter: QueryFilter;
  availableServices: string[];
  points: DataPoint[];
}

type ExplorerPayload = CatalogView | DescriptionView | SeriesView;
type ToolResultLike = Awaited<ReturnType<App['callServerTool']>>;

interface AppState {
  currentData: ExplorerPayload | null;
  error: string | null;
  loading: boolean;
  loadingLabel: string;
}

const SERIES_COLORS = [
  'var(--series-1)',
  'var(--series-2)',
  'var(--series-3)',
  'var(--series-4)',
];

const SVG_NS = 'http://www.w3.org/2000/svg';

const state: AppState = {
  currentData: null,
  error: null,
  loading: true,
  loadingLabel: 'Connecting to Metrics Explorer...',
};

const rootEl = document.getElementById('app') as HTMLElement;

let hasToolEvent = false;

const app = new App({ name: 'Metrics Explorer', version: '1.0.0' }, {});

function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  className?: string,
  text?: string,
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function svgEl<K extends keyof SVGElementTagNameMap>(
  tag: K,
  attrs: Record<string, string | number> = {},
): SVGElementTagNameMap[K] {
  const node = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs)) {
    node.setAttribute(k, String(v));
  }
  return node;
}

function isExplorerPayload(val: unknown): val is ExplorerPayload {
  if (!val || typeof val !== 'object') return false;
  const view = (val as { view?: unknown }).view;
  return view === 'list' || view === 'describe' || view === 'series';
}

function extractTextContent(result: { content?: unknown[] }): string {
  if (!Array.isArray(result.content)) return '';
  const parts: string[] = [];
  for (const block of result.content) {
    if (
      block &&
      typeof block === 'object' &&
      (block as { type?: unknown }).type === 'text' &&
      typeof (block as { text?: unknown }).text === 'string'
    ) {
      parts.push((block as { text: string }).text);
    }
  }
  return parts.join('\n').trim();
}

function handleToolResult(result: ToolResultLike): void {
  state.loading = false;
  if (result.isError) {
    state.error = extractTextContent(result) || 'Tool request failed.';
    render();
    return;
  }

  state.error = null;
  if (isExplorerPayload(result.structuredContent)) {
    state.currentData = result.structuredContent;
  }
  render();
}

async function invokeTool(name: string, args: Record<string, unknown>, label: string): Promise<void> {
  state.loading = true;
  state.loadingLabel = label;
  render();

  try {
    const res = await app.callServerTool({ name, arguments: args });
    handleToolResult(res);
  } catch (err) {
    state.loading = false;
    state.error = err instanceof Error ? err.message : 'Unexpected tool call error.';
    render();
  }
}

function formatCompact(value: number, unit: string): string {
  const abs = Math.abs(value);
  if (unit === 'USD') {
    if (abs >= 1_000_000) return `$${(value / 1_000_000).toFixed(1)}M`;
    if (abs >= 1_000) return `$${(value / 1_000).toFixed(1)}k`;
    if (abs >= 100) return `$${Math.round(value)}`;
    return `$${value.toFixed(2)}`;
  }
  if (unit === 'ms') {
    if (abs >= 1_000) return `${(value / 1_000).toFixed(2)}s`;
    return `${Math.round(value)} ms`;
  }
  if (abs >= 1_000_000_000) return `${(value / 1_000_000_000).toFixed(1)}B`;
  if (abs >= 1_000_000) return `${(value / 1_000_000).toFixed(1)}M`;
  if (abs >= 1_000) return `${(value / 1_000).toFixed(1)}k`;
  return String(Math.round(value));
}

function formatExact(value: number, unit: string): string {
  if (unit === 'USD') {
    return `$${value.toLocaleString('en-US', {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    })}`;
  }
  if (unit === 'ms') {
    return `${value.toLocaleString('en-US', { maximumFractionDigits: 1 })} ms`;
  }
  return Math.round(value).toLocaleString('en-US');
}

function niceCeiling(maxVal: number): number {
  if (maxVal <= 0) return 10;
  const exp = Math.floor(Math.log10(maxVal));
  const base = Math.pow(10, exp);
  const frac = maxVal / base;
  let niceFrac = 10;
  if (frac <= 1) niceFrac = 1;
  else if (frac <= 1.5) niceFrac = 1.5;
  else if (frac <= 2) niceFrac = 2;
  else if (frac <= 2.5) niceFrac = 2.5;
  else if (frac <= 3) niceFrac = 3;
  else if (frac <= 4) niceFrac = 4;
  else if (frac <= 5) niceFrac = 5;
  else if (frac <= 6) niceFrac = 6;
  else if (frac <= 8) niceFrac = 8;
  return niceFrac * base;
}

function renderErrorBanner(): HTMLElement | null {
  if (!state.error) return null;

  const banner = el('div', 'banner');
  banner.setAttribute('role', 'alert');

  const body = el('div', 'banner-body');
  body.appendChild(el('div', 'banner-title', 'Request blocked or failed'));
  body.appendChild(el('div', 'banner-message', state.error));

  if (state.currentData === null) {
    const actions = el('div', 'banner-actions');
    const catalogBtn = el('button', 'btn', 'View Metrics Catalog');
    catalogBtn.type = 'button';
    catalogBtn.addEventListener('click', () => {
      void invokeTool('list_metrics', {}, 'Loading metrics catalog...');
    });
    actions.appendChild(catalogBtn);
    body.appendChild(actions);
  }

  const closeBtn = el('button', 'banner-close', '×');
  closeBtn.type = 'button';
  closeBtn.setAttribute('aria-label', 'Dismiss error');
  closeBtn.addEventListener('click', () => {
    state.error = null;
    render();
  });

  banner.appendChild(body);
  banner.appendChild(closeBtn);
  return banner;
}

function renderLoadingBadge(): HTMLElement | null {
  if (!state.loading) return null;
  const badge = el('span', 'loading-pill');
  badge.appendChild(el('span', 'spinner'));
  badge.appendChild(el('span', undefined, state.loadingLabel));
  return badge;
}

function renderListView(data: CatalogView): HTMLElement {
  const panel = el('section', 'panel');

  const header = el('div', 'header-bar');
  const titleGroup = el('div', 'header-title-group');
  const titleRow = el('div', 'header-title-row');
  titleRow.appendChild(el('h1', undefined, 'Metrics Explorer'));
  const loadingBadge = renderLoadingBadge();
  if (loadingBadge) titleRow.appendChild(loadingBadge);
  titleGroup.appendChild(titleRow);
  titleGroup.appendChild(
    el('div', 'subtitle', 'Select a metric to inspect specifications or explore daily time series.'),
  );

  const identity = el('div', 'identity-strip');
  identity.appendChild(el('span', 'pill pill-info', `User: ${data.user}`));
  if (data.roles.length === 0) {
    identity.appendChild(el('span', 'pill pill-muted', 'No roles'));
  } else {
    for (const role of data.roles) {
      identity.appendChild(el('span', 'pill', role));
    }
  }

  header.appendChild(titleGroup);
  header.appendChild(identity);
  panel.appendChild(header);

  const tableWrap = el('div', `table-wrap${state.loading ? ' is-busy' : ''}`);
  const table = el('table');

  const thead = el('thead');
  const headRow = el('tr');
  for (const col of ['Metric', 'Unit', 'Required Role', 'Access', 'Actions']) {
    headRow.appendChild(el('th', undefined, col));
  }
  thead.appendChild(headRow);
  table.appendChild(thead);

  const tbody = el('tbody');
  for (const item of data.metrics) {
    const tr = el('tr');

    const metricTd = el('td');
    const metricCell = el('div', 'metric-cell');
    metricCell.appendChild(el('span', 'metric-name', item.name));
    metricCell.appendChild(el('span', 'metric-key mono', item.key));
    metricTd.appendChild(metricCell);

    const unitTd = el('td');
    unitTd.appendChild(el('span', 'pill pill-muted', item.unit));

    const roleTd = el('td');
    const roleText = item.requiredRole ? item.requiredRole : 'any';
    roleTd.appendChild(el('span', item.requiredRole ? 'pill' : 'pill pill-muted', roleText));

    const accessTd = el('td');
    accessTd.appendChild(
      el(
        'span',
        item.accessible ? 'pill pill-success' : 'pill pill-locked',
        item.accessible ? 'Unlocked' : 'Locked',
      ),
    );

    const actionsTd = el('td');
    const actions = el('div', 'actions-cell');

    const specsBtn = el('button', 'btn', 'Specs');
    specsBtn.type = 'button';
    specsBtn.disabled = state.loading;
    specsBtn.addEventListener('click', () => {
      void invokeTool('describe_metric', { metric: item.key }, `Loading specs for ${item.key}...`);
    });

    const exploreBtn = el('button', 'btn btn-primary', 'Explore');
    exploreBtn.type = 'button';
    exploreBtn.disabled = state.loading;
    exploreBtn.addEventListener('click', () => {
      void invokeTool(
        'get_metric',
        { metric: item.key, service: 'all', days: 7, group_by: 'total' },
        `Loading ${item.key}...`,
      );
    });

    actions.appendChild(specsBtn);
    actions.appendChild(exploreBtn);
    actionsTd.appendChild(actions);

    tr.appendChild(metricTd);
    tr.appendChild(unitTd);
    tr.appendChild(roleTd);
    tr.appendChild(accessTd);
    tr.appendChild(actionsTd);
    tbody.appendChild(tr);
  }
  table.appendChild(tbody);
  tableWrap.appendChild(table);
  panel.appendChild(tableWrap);

  return panel;
}

function renderDescribeView(data: DescriptionView): HTMLElement {
  const panel = el('section', 'panel');

  const header = el('div', 'header-bar');
  const navLeft = el('div', 'nav-left');

  const backBtn = el('button', 'btn', '← Back to Catalog');
  backBtn.type = 'button';
  backBtn.disabled = state.loading;
  backBtn.addEventListener('click', () => {
    void invokeTool('list_metrics', {}, 'Loading metrics catalog...');
  });
  navLeft.appendChild(backBtn);

  const titleRow = el('div', 'header-title-row');
  titleRow.appendChild(el('h2', undefined, data.name));
  titleRow.appendChild(el('span', 'pill pill-muted mono', data.key));
  const loadingBadge = renderLoadingBadge();
  if (loadingBadge) titleRow.appendChild(loadingBadge);

  header.appendChild(navLeft);
  header.appendChild(titleRow);
  panel.appendChild(header);

  const body = el('div', `spec-body${state.loading ? ' is-busy' : ''}`);
  body.appendChild(el('p', 'spec-desc', data.description));

  const grid = el('div', 'spec-grid');

  const unitItem = el('div', 'spec-item');
  unitItem.appendChild(el('div', 'spec-label', 'Unit'));
  const unitVal = el('div', 'spec-value');
  unitVal.appendChild(el('span', 'pill pill-muted', data.unit));
  unitItem.appendChild(unitVal);

  const dimItem = el('div', 'spec-item');
  dimItem.appendChild(el('div', 'spec-label', 'Dimensions'));
  const dimVal = el('div', 'spec-value');
  for (const d of data.dimensions) {
    dimVal.appendChild(el('span', 'pill mono', d));
  }
  dimItem.appendChild(dimVal);

  const roleItem = el('div', 'spec-item');
  roleItem.appendChild(el('div', 'spec-label', 'Required Role'));
  const roleVal = el('div', 'spec-value');
  roleVal.appendChild(
    el('span', data.requiredRole ? 'pill' : 'pill pill-muted', data.requiredRole || 'any'),
  );
  roleItem.appendChild(roleVal);

  const accessItem = el('div', 'spec-item');
  accessItem.appendChild(el('div', 'spec-label', 'Access Status'));
  const accessVal = el('div', 'spec-value');
  accessVal.appendChild(
    el(
      'span',
      data.accessible ? 'pill pill-success' : 'pill pill-locked',
      data.accessible ? 'Unlocked' : 'Locked',
    ),
  );
  accessItem.appendChild(accessVal);

  grid.appendChild(unitItem);
  grid.appendChild(dimItem);
  grid.appendChild(roleItem);
  grid.appendChild(accessItem);
  body.appendChild(grid);

  const footer = el('div', 'spec-footer');
  const exploreBtn = el('button', 'btn btn-primary', 'Explore Time Series →');
  exploreBtn.type = 'button';
  exploreBtn.disabled = state.loading;
  exploreBtn.addEventListener('click', () => {
    void invokeTool(
      'get_metric',
      { metric: data.key, service: 'all', days: 7, group_by: 'total' },
      `Loading ${data.key}...`,
    );
  });
  footer.appendChild(exploreBtn);
  body.appendChild(footer);

  panel.appendChild(body);
  return panel;
}

function renderSummaryStats(data: SeriesView): HTMLElement {
  const grid = el('div', 'stats-grid');
  const points = data.points;

  if (points.length === 0) {
    const emptyCard = el('div', 'stat-card');
    emptyCard.appendChild(el('div', 'stat-label', 'Points'));
    emptyCard.appendChild(el('div', 'stat-value', '0'));
    grid.appendChild(emptyCard);
    return grid;
  }

  // Group daily values across dates so multi-series sums/latest reflect daily totals cleanly.
  const dailyTotals = new Map<string, number>();
  const dailyMax = new Map<string, number>();
  for (const pt of points) {
    dailyTotals.set(pt.date, (dailyTotals.get(pt.date) ?? 0) + pt.value);
    const prevMax = dailyMax.get(pt.date);
    dailyMax.set(pt.date, prevMax === undefined ? pt.value : Math.max(prevMax, pt.value));
  }

  const dates = Array.from(dailyTotals.keys()).sort();
  const latestDate = dates[dates.length - 1];
  const isLatency = data.unit === 'ms';

  const seriesValues = isLatency
    ? dates.map((d) => dailyMax.get(d) ?? 0)
    : dates.map((d) => dailyTotals.get(d) ?? 0);

  const total = seriesValues.reduce((acc, v) => acc + v, 0);
  const avg = total / seriesValues.length;
  const latest = seriesValues[seriesValues.length - 1];
  const peak = Math.max(...points.map((p) => p.value));

  const cards: Array<[string, string]> = isLatency
    ? [
        ['Days', String(dates.length)],
        ['Daily Avg Peak', formatCompact(avg, data.unit)],
        [`Latest (${latestDate.slice(5)})`, formatCompact(latest, data.unit)],
        ['Window Peak', formatCompact(peak, data.unit)],
      ]
    : [
        ['Window Total', formatCompact(total, data.unit)],
        ['Daily Average', formatCompact(avg, data.unit)],
        [`Latest (${latestDate.slice(5)})`, formatCompact(latest, data.unit)],
        ['Peak Point', formatCompact(peak, data.unit)],
      ];

  for (const [label, value] of cards) {
    const card = el('div', 'stat-card');
    card.appendChild(el('div', 'stat-label', label));
    card.appendChild(el('div', 'stat-value', value));
    grid.appendChild(card);
  }
  return grid;
}

function renderChart(data: SeriesView): HTMLElement {
  const section = el('div', 'chart-section');

  if (data.points.length === 0) {
    const empty = el('div', 'empty-state');
    empty.appendChild(el('div', undefined, 'No data points available for this filter.'));
    section.appendChild(empty);
    return section;
  }

  const byService = new Map<string, Map<string, number>>();
  const dateSet = new Set<string>();
  for (const pt of data.points) {
    dateSet.add(pt.date);
    let serviceMap = byService.get(pt.service);
    if (!serviceMap) {
      serviceMap = new Map<string, number>();
      byService.set(pt.service, serviceMap);
    }
    serviceMap.set(pt.date, pt.value);
  }

  const dates = Array.from(dateSet).sort();
  const seriesNames = Array.from(byService.keys()).sort((a, b) => {
    if (a === 'all') return -1;
    if (b === 'all') return 1;
    return a.localeCompare(b);
  });

  // Legend
  const legend = el('div', 'legend');
  seriesNames.forEach((svc, idx) => {
    const color = SERIES_COLORS[idx % SERIES_COLORS.length];
    const item = el('span', 'legend-item');
    const swatch = el('span', 'legend-swatch');
    swatch.style.background = color;
    item.appendChild(swatch);
    item.appendChild(el('span', undefined, svc === 'all' ? 'All Services (Total)' : svc));
    legend.appendChild(item);
  });
  section.appendChild(legend);

  const chartWrap = el('div', 'chart-wrap');
  const tooltip = el('div', 'chart-tooltip');
  tooltip.hidden = true;

  const width = 720;
  const height = 270;
  const margin = { top: 16, right: 18, bottom: 34, left: 66 };
  const plotW = width - margin.left - margin.right;
  const plotH = height - margin.top - margin.bottom;

  const maxRaw = Math.max(...data.points.map((p) => p.value), 0);
  const yMax = niceCeiling(maxRaw);

  const xForIndex = (idx: number): number => {
    if (dates.length <= 1) return margin.left + plotW / 2;
    return margin.left + (idx / (dates.length - 1)) * plotW;
  };
  const yForValue = (val: number): number => {
    return margin.top + plotH - (val / yMax) * plotH;
  };

  const svg = svgEl('svg', {
    class: 'chart-svg',
    viewBox: `0 0 ${width} ${height}`,
    role: 'img',
    'aria-label': `${data.name} time series chart`,
  });

  // Y-axis gridlines & labels
  const gridSteps = 4;
  for (let i = 0; i <= gridSteps; i++) {
    const val = (yMax * i) / gridSteps;
    const y = yForValue(val);
    svg.appendChild(
      svgEl('line', {
        class: i === 0 ? 'chart-axis-line' : 'chart-grid-line',
        x1: margin.left,
        y1: y,
        x2: margin.left + plotW,
        y2: y,
      }),
    );

    const tick = svgEl('text', {
      class: 'chart-tick-text',
      x: margin.left - 8,
      y: y + 4,
      'text-anchor': 'end',
    });
    tick.textContent = formatCompact(val, data.unit);
    svg.appendChild(tick);
  }

  // X-axis date ticks (up to ~6 evenly spaced labels)
  const tickCount = Math.min(dates.length, 6);
  const tickIndices = new Set<number>();
  if (dates.length === 1) {
    tickIndices.add(0);
  } else {
    for (let i = 0; i < tickCount; i++) {
      const idx = Math.round((i * (dates.length - 1)) / (tickCount - 1));
      tickIndices.add(idx);
    }
  }
  for (const idx of tickIndices) {
    const x = xForIndex(idx);
    const label = svgEl('text', {
      class: 'chart-tick-text',
      x,
      y: margin.top + plotH + 20,
      'text-anchor': 'middle',
    });
    label.textContent = dates[idx].slice(5); // MM-DD
    svg.appendChild(label);
  }

  const showTooltip = (
    x: number,
    y: number,
    date: string,
    service: string,
    value: number,
    color: string,
    dot: SVGCircleElement,
  ): void => {
    dot.setAttribute('r', '5.5');
    tooltip.replaceChildren();

    tooltip.appendChild(el('div', 'chart-tooltip-date', date));
    const row = el('div', 'chart-tooltip-row');
    const swatch = el('span', 'legend-swatch');
    swatch.style.background = color;
    row.appendChild(swatch);
    row.appendChild(el('span', undefined, service === 'all' ? 'total' : service));
    row.appendChild(el('span', 'chart-tooltip-val', formatExact(value, data.unit)));
    tooltip.appendChild(row);

    const leftPct = Math.min(86, Math.max(14, (x / width) * 100));
    const topPct = (y / height) * 100;
    tooltip.style.left = `${leftPct}%`;
    if (y < 64) {
      tooltip.style.top = `${topPct + 6}%`;
      tooltip.style.transform = 'translate(-50%, 8%)';
    } else {
      tooltip.style.top = `${topPct}%`;
      tooltip.style.transform = 'translate(-50%, -112%)';
    }
    tooltip.hidden = false;
  };

  const hideTooltip = (dot: SVGCircleElement): void => {
    dot.setAttribute('r', '3.5');
    tooltip.hidden = true;
  };

  // Lines and interactive points per series
  seriesNames.forEach((svc, sIdx) => {
    const color = SERIES_COLORS[sIdx % SERIES_COLORS.length];
    const svcMap = byService.get(svc)!;

    const coords: Array<{ x: number; y: number; date: string; value: number }> = [];
    dates.forEach((date, dIdx) => {
      const val = svcMap.get(date);
      if (val !== undefined) {
        coords.push({ x: xForIndex(dIdx), y: yForValue(val), date, value: val });
      }
    });

    if (coords.length > 1) {
      const ptsAttr = coords.map((c) => `${c.x.toFixed(1)},${c.y.toFixed(1)}`).join(' ');
      svg.appendChild(
        svgEl('polyline', {
          fill: 'none',
          stroke: color,
          'stroke-width': 2.25,
          'stroke-linejoin': 'round',
          'stroke-linecap': 'round',
          points: ptsAttr,
        }),
      );
    }

    for (const pt of coords) {
      const dot = svgEl('circle', {
        class: 'chart-point-dot',
        cx: pt.x.toFixed(1),
        cy: pt.y.toFixed(1),
        r: 3.5,
        fill: color,
        stroke: 'var(--bg-primary)',
        'stroke-width': 1.5,
      });

      const hit = svgEl('circle', {
        class: 'chart-point-hit',
        cx: pt.x.toFixed(1),
        cy: pt.y.toFixed(1),
        r: 11,
        tabindex: 0,
        'aria-label': `${pt.date} ${svc}: ${formatExact(pt.value, data.unit)}`,
      });

      hit.addEventListener('mouseenter', () => {
        showTooltip(pt.x, pt.y, pt.date, svc, pt.value, color, dot);
      });
      hit.addEventListener('focus', () => {
        showTooltip(pt.x, pt.y, pt.date, svc, pt.value, color, dot);
      });
      hit.addEventListener('mouseleave', () => {
        hideTooltip(dot);
      });
      hit.addEventListener('blur', () => {
        hideTooltip(dot);
      });

      svg.appendChild(dot);
      svg.appendChild(hit);
    }
  });

  chartWrap.appendChild(svg);
  chartWrap.appendChild(tooltip);
  section.appendChild(chartWrap);
  return section;
}

function renderSeriesView(data: SeriesView): HTMLElement {
  const panel = el('section', 'panel');

  // Top navigation bar
  const header = el('div', 'header-bar');
  const navLeft = el('div', 'nav-left');

  const catalogBtn = el('button', 'btn', '← Catalog');
  catalogBtn.type = 'button';
  catalogBtn.disabled = state.loading;
  catalogBtn.addEventListener('click', () => {
    void invokeTool('list_metrics', {}, 'Loading metrics catalog...');
  });

  const specsBtn = el('button', 'btn', 'Specs');
  specsBtn.type = 'button';
  specsBtn.disabled = state.loading;
  specsBtn.addEventListener('click', () => {
    void invokeTool('describe_metric', { metric: data.key }, `Loading specs for ${data.key}...`);
  });

  navLeft.appendChild(catalogBtn);
  navLeft.appendChild(specsBtn);
  navLeft.appendChild(el('h2', undefined, data.name));
  navLeft.appendChild(el('span', 'pill pill-muted', data.unit));
  const loadingBadge = renderLoadingBadge();
  if (loadingBadge) navLeft.appendChild(loadingBadge);

  const identity = el('div', 'identity-strip');
  identity.appendChild(el('span', 'pill pill-info', `User: ${data.user}`));
  if (data.requiredRole) {
    identity.appendChild(el('span', 'pill', `Role: ${data.requiredRole}`));
  }

  header.appendChild(navLeft);
  header.appendChild(identity);
  panel.appendChild(header);

  // Summary KPIs
  panel.appendChild(renderSummaryStats(data));

  // Interactive filter controls
  const controls = el('div', 'controls-bar');
  const controlsLeft = el('div', 'controls-left');

  // 1. Service <select>
  const serviceGroup = el('div', 'control-group');
  const serviceLabel = el('label', 'control-label', 'Service');
  serviceLabel.htmlFor = 'filter-service';
  const serviceSelect = el('select');
  serviceSelect.id = 'filter-service';
  serviceSelect.disabled = state.loading;

  const services = data.availableServices.length > 0 ? data.availableServices : ['all'];
  for (const svc of services) {
    const opt = el('option', undefined, svc === 'all' ? 'All services' : svc);
    opt.value = svc;
    if (svc === data.filter.service) opt.selected = true;
    serviceSelect.appendChild(opt);
  }

  serviceSelect.addEventListener('change', () => {
    const nextService = serviceSelect.value;
    const nextGroupBy = nextService === 'all' ? data.filter.groupBy : 'service';
    void invokeTool(
      'get_metric',
      {
        metric: data.key,
        service: nextService,
        days: data.filter.days,
        group_by: nextGroupBy,
      },
      `Updating ${data.key}...`,
    );
  });
  serviceGroup.appendChild(serviceLabel);
  serviceGroup.appendChild(serviceSelect);

  // 2. Window <select>
  const daysGroup = el('div', 'control-group');
  const daysLabel = el('label', 'control-label', 'Window');
  daysLabel.htmlFor = 'filter-days';
  const daysSelect = el('select');
  daysSelect.id = 'filter-days';
  daysSelect.disabled = state.loading;

  const dayOptions = new Set<number>([7, 14, 30, data.filter.days]);
  const sortedDays = Array.from(dayOptions)
    .filter((d) => Number.isFinite(d) && d > 0)
    .sort((a, b) => a - b);

  for (const d of sortedDays) {
    const opt = el('option', undefined, `${d} days`);
    opt.value = String(d);
    if (d === data.filter.days) opt.selected = true;
    daysSelect.appendChild(opt);
  }

  daysSelect.addEventListener('change', () => {
    const nextDays = Number(daysSelect.value);
    void invokeTool(
      'get_metric',
      {
        metric: data.key,
        service: data.filter.service,
        days: nextDays,
        group_by: data.filter.groupBy,
      },
      `Updating ${data.key}...`,
    );
  });
  daysGroup.appendChild(daysLabel);
  daysGroup.appendChild(daysSelect);

  // 3. Plot Mode segmented toggle
  const modeGroup = el('div', 'control-group');
  modeGroup.appendChild(el('span', 'control-label', 'Plot Mode'));
  const segmented = el('div', 'segmented');
  const isSingleService = data.filter.service !== 'all';

  const totalBtn = el(
    'button',
    `segmented-btn${!isSingleService && data.filter.groupBy === 'total' ? ' active' : ''}`,
    'Total (1 series)',
  );
  totalBtn.type = 'button';
  totalBtn.disabled = state.loading || isSingleService;
  if (isSingleService) {
    totalBtn.title = "Select 'All services' to switch between Total and By Service";
  }
  totalBtn.addEventListener('click', () => {
    if (data.filter.groupBy === 'total') return;
    void invokeTool(
      'get_metric',
      {
        metric: data.key,
        service: data.filter.service,
        days: data.filter.days,
        group_by: 'total',
      },
      `Updating ${data.key}...`,
    );
  });

  const byServiceBtn = el(
    'button',
    `segmented-btn${isSingleService || data.filter.groupBy === 'service' ? ' active' : ''}`,
    'By Service (multi-series)',
  );
  byServiceBtn.type = 'button';
  byServiceBtn.disabled = state.loading || isSingleService;
  if (isSingleService) {
    byServiceBtn.title = `Showing single service: ${data.filter.service}`;
  }
  byServiceBtn.addEventListener('click', () => {
    if (data.filter.groupBy === 'service') return;
    void invokeTool(
      'get_metric',
      {
        metric: data.key,
        service: data.filter.service,
        days: data.filter.days,
        group_by: 'service',
      },
      `Updating ${data.key}...`,
    );
  });

  segmented.appendChild(totalBtn);
  segmented.appendChild(byServiceBtn);
  modeGroup.appendChild(segmented);

  controlsLeft.appendChild(serviceGroup);
  controlsLeft.appendChild(daysGroup);
  controlsLeft.appendChild(modeGroup);
  controls.appendChild(controlsLeft);
  panel.appendChild(controls);

  // SVG Chart
  panel.appendChild(renderChart(data));

  // Data Table (sorted descending by date, then ascending by service)
  const sortedPoints = [...data.points].sort((a, b) => {
    const dateCmp = b.date.localeCompare(a.date);
    if (dateCmp !== 0) return dateCmp;
    return a.service.localeCompare(b.service);
  });

  panel.appendChild(
    el('div', 'series-table-header', `Daily Observations (${sortedPoints.length})`),
  );

  const tableWrap = el('div', `table-wrap${state.loading ? ' is-busy' : ''}`);
  const table = el('table');
  const thead = el('thead');
  const headRow = el('tr');
  headRow.appendChild(el('th', undefined, 'Date'));
  headRow.appendChild(el('th', undefined, 'Service'));
  headRow.appendChild(el('th', 'num-col', `Value (${data.unit})`));
  thead.appendChild(headRow);
  table.appendChild(thead);

  const tbody = el('tbody');
  for (const pt of sortedPoints) {
    const tr = el('tr');
    tr.appendChild(el('td', 'mono', pt.date));
    tr.appendChild(el('td', undefined, pt.service));
    tr.appendChild(el('td', 'num-col', formatExact(pt.value, data.unit)));
    tbody.appendChild(tr);
  }
  table.appendChild(tbody);
  tableWrap.appendChild(table);
  panel.appendChild(tableWrap);

  return panel;
}

function renderEmptyState(): HTMLElement {
  const panel = el('section', 'panel');
  const empty = el('div', 'empty-state');
  if (state.loading) {
    const badge = renderLoadingBadge();
    if (badge) empty.appendChild(badge);
  } else {
    empty.appendChild(el('div', undefined, 'Metrics Explorer ready.'));
    const btn = el('button', 'btn btn-primary', 'Load Metrics Catalog');
    btn.type = 'button';
    btn.addEventListener('click', () => {
      void invokeTool('list_metrics', {}, 'Loading metrics catalog...');
    });
    empty.appendChild(btn);
  }
  panel.appendChild(empty);
  return panel;
}

function render(): void {
  const nodes: HTMLElement[] = [];

  const banner = renderErrorBanner();
  if (banner) nodes.push(banner);

  if (!state.currentData) {
    if (!state.error) {
      nodes.push(renderEmptyState());
    }
  } else {
    switch (state.currentData.view) {
      case 'list':
        nodes.push(renderListView(state.currentData));
        break;
      case 'describe':
        nodes.push(renderDescribeView(state.currentData));
        break;
      case 'series':
        nodes.push(renderSeriesView(state.currentData));
        break;
    }
  }

  rootEl.replaceChildren(...nodes);
}

function applyHostContext(ctx: ReturnType<App['getHostContext']>): void {
  if (!ctx) return;
  if (ctx.theme) applyDocumentTheme(ctx.theme);
  if (ctx.styles?.variables) applyHostStyleVariables(ctx.styles.variables);
  if (ctx.styles?.css?.fonts) applyHostFonts(ctx.styles.css.fonts);
}

// Register all handlers before calling app.connect() so no initial notification is missed.
app.ontoolinput = ({ arguments: args }) => {
  hasToolEvent = true;
  state.loading = true;
  const metric = args && typeof args.metric === 'string' ? args.metric : '';
  state.loadingLabel = metric ? `Loading ${metric}...` : 'Loading metrics catalog...';
  render();
};

app.ontoolresult = (result) => {
  hasToolEvent = true;
  handleToolResult(result);
};

app.ontoolcancelled = (params) => {
  hasToolEvent = true;
  state.loading = false;
  state.error = params.reason ? `Tool call cancelled: ${params.reason}` : 'Tool call cancelled.';
  render();
};

app.onhostcontextchanged = (ctx) => {
  applyHostContext(ctx);
};

render();

async function init(): Promise<void> {
  try {
    await app.connect();
    applyHostContext(app.getHostContext());
    if (!hasToolEvent && state.currentData === null && !state.error) {
      state.loading = false;
      render();
    }
  } catch (err) {
    state.loading = false;
    state.error = err instanceof Error ? err.message : 'Failed to connect to MCP host.';
    render();
  }
}

void init();

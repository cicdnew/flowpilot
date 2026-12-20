export type TaskStatus = 'pending' | 'queued' | 'running' | 'completed' | 'failed' | 'cancelled' | 'retrying';

export interface TaskStep {
  action: string;
  selector?: string;
  value?: string;
  timeout?: number;
  condition?: string;
  label?: string;
  jumpTo?: string;
  varName?: string;
  operator?: string;
  maxLoops?: number;
  target?: string;
  source?: string;
  keys?: string;
  duration?: number;
  domain?: string;
  name?: string;
  path?: string;
  data?: string;
  strategy?: string;
}

export interface SelectorCandidate {
  selector: string;
  strategy: string;
  score: number;
}

export interface RecordedStep {
  index: number;
  action: string;
  selector?: string;
  value?: string;
  timeout?: number;
  snapshotId?: string;
  selectorCandidates?: SelectorCandidate[];
  timestamp: string;
}

export interface RecordedFlow {
  id: string;
  name: string;
  description?: string;
  steps: RecordedStep[];
  originUrl: string;
  createdAt: string;
  updatedAt: string;
}

export interface BatchGroup {
  id: string;
  flowId: string;
  name: string;
  total: number;
  createdAt: string;
}

export interface PaginatedTasks {
  tasks: Task[];
  total: number;
  page: number;
  pageSize: number;
  totalPages: number;
}

export interface BatchProgress {
  batchId: string;
  total: number;
  pending: number;
  queued: number;
  running: number;
  completed: number;
  failed: number;
  cancelled: number;
}

export type ProxyRoutingFallback = 'strict' | 'any_healthy' | 'direct';

export interface ProxyConfig {
  server: string;
  protocol?: string;
  username?: string;
  password?: string;
  geo?: string;
  fallback?: ProxyRoutingFallback;
  unique?: boolean;
}

export interface LogEntry {
  timestamp: string;
  level: string;
  message: string;
}

export interface NetworkLog {
  taskId: string;
  stepIndex: number;
  requestUrl: string;
  method: string;
  statusCode: number;
  mimeType?: string;
  requestHeaders?: string;
  responseHeaders?: string;
  requestSize: number;
  responseSize: number;
  durationMs: number;
  error?: string;
  timestamp: string;
}

export interface TaskResult {
  taskId: string;
  success: boolean;
  extractedData?: Record<string, string>;
  screenshots?: string[];
  logs: LogEntry[];
  stepLogs?: StepLog[];
  networkLogs?: NetworkLog[];
  duration: number;
  error?: string;
  assignedProxy?: string;
  assignedProxyGeo?: string;
  browserPid?: number;
}

export interface TaskLoggingPolicy {
  captureStepLogs?: boolean;
  captureNetworkLogs?: boolean;
  captureScreenshots?: boolean;
  maxExecutionLogs?: number;
}

export interface Task {
  id: string;
  name: string;
  url: string;
  steps: TaskStep[];
  proxy: ProxyConfig;
  priority: number;
  status: TaskStatus;
  retryCount: number;
  maxRetries: number;
  timeout?: number;
  error?: string;
  result?: TaskResult;
  createdAt: string;
  startedAt?: string;
  completedAt?: string;
  tags?: string[];
  batchId?: string;
  flowId?: string;
  loggingPolicy?: TaskLoggingPolicy;
  isolatedBrowser?: boolean;
  browserProfileId?: string;
  skipHistorySeed?: boolean;
  assignedProxy?: string;
  assignedProxyGeo?: string;
  browserPid?: number;
}

export interface Proxy {
  id: string;
  server: string;
  protocol: string;
  username?: string;
  password?: string;
  geo?: string;
  city?: string;
  proxyType?: string;
  providerId?: string;
  providerName?: string;
  exitIp?: string;
  status: string;
  latency: number;
  successRate: number;
  totalUsed: number;
  maxRequestsPerMinute?: number;
  lastChecked?: string;
  createdAt: string;
  localEndpoint?: string;
  localEndpointOn?: boolean;
  localAuthEnabled?: boolean;
  activeLocalUsers?: number;
  activeReservations?: number;
}

export type ProxyMode = 'auto' | 'gateway' | 'direct';
export type ProxyRotationStrategy = 'weighted_best' | 'round_robin' | 'random' | 'least_used' | 'lowest_latency';
export type ProviderSetupMode = 'api_sync' | 'gateway_template' | 'api_or_manual';

export interface ProxyProviderPreset {
  id: string;
  name: string;
  website: string;
  category: string;
  tier: string;
  startingPrice: string;
  protocols: string[];
  proxyTypes: string[];
  setupMode: ProviderSetupMode;
  authType: string;
  authHeaderName?: string;
  authQueryParam?: string;
  apiEndpoint?: string;
  apiDocsUrl?: string;
  httpMethod?: string;
  requestBody?: string;
  responseFormat?: string;
  gatewayHost?: string;
  gatewayPort?: number;
  gatewayProtocol?: string;
  usernameTemplate?: string;
  supportsGeo: boolean;
  supportsSticky: boolean;
  supportsRotating: boolean;
  supportsFreeTier: boolean;
  supportsApi: boolean;
  verifiedEndpoint: boolean;
  featured?: boolean;
  oneClickZeroKey?: boolean;
  highlights?: string;
  setupHint?: string;
}

export interface ProxyProviderView {
  id: string;
  presetId: string;
  name: string;
  category?: string;
  setupMode: string;
  enabled: boolean;
  authType?: string;
  authHeaderName?: string;
  authQueryParam?: string;
  apiUrl?: string;
  apiKey?: string;
  username?: string;
  password?: string;
  gatewayHost?: string;
  gatewayPort?: number;
  protocol?: string;
  proxyType?: string;
  country?: string;
  city?: string;
  sessionCount?: number;
  sessionTtl?: string;
  responseFormat?: string;
  httpMethod?: string;
  requestBody?: string;
  autoSyncMinutes?: number;
  customTemplate?: string;
  lastSyncAt?: string;
  lastSyncCount?: number;
  lastError?: string;
  createdAt: string;
  updatedAt: string;
  hasApiKey: boolean;
  hasUsername: boolean;
  hasPassword: boolean;
  totalProxies: number;
  healthyProxies: number;
}

export interface ProxyProviderInput {
  id?: string;
  presetId: string;
  name?: string;
  setupMode?: string;
  enabled?: boolean;
  authType?: string;
  authHeaderName?: string;
  authQueryParam?: string;
  apiUrl?: string;
  apiKey?: string;
  username?: string;
  password?: string;
  gatewayHost?: string;
  gatewayPort?: number;
  protocol?: string;
  proxyType?: string;
  country?: string;
  city?: string;
  sessionCount?: number;
  sessionTtl?: string;
  responseFormat?: string;
  httpMethod?: string;
  requestBody?: string;
  autoSyncMinutes?: number;
  customTemplate?: string;
}

export interface ProviderSyncResult {
  providerId: string;
  providerName: string;
  fetched: number;
  added: number;
  updated: number;
  skipped: number;
  durationMs: number;
  syncedAt: string;
  error?: string;
}

export interface ProviderTestResult {
  ok: boolean;
  latencyMs: number;
  exitIp?: string;
  country?: string;
  sampleProxy?: string;
  proxyCount?: number;
  message?: string;
  error?: string;
}

export interface ProxyEngineSettings {
  proxyMode: ProxyMode;
  strategy: ProxyRotationStrategy;
  healthCheckUrl: string;
  healthCheckInterval: number;
  healthCheckConcurrency: number;
  maxFailures: number;
  cooldownSeconds: number;
  autoRotateOnFail: boolean;
  autoSyncEnabled: boolean;
}

export interface ProxyProviderCatalogStats {
  total: number;
  zeroKey: number;
  apiSync: number;
  gateway: number;
  categories: Record<string, number>;
}

export interface RuntimeConfig {
  queueConcurrency: number;
  proxyConcurrency: number;
  browserPoolSize: number;
  browserMaxTabs: number;
  processPerTask: boolean;
  uniqueProxyPerProcess: boolean;
}

export interface BulkProxyInput {
  server: string;
  protocol?: string;
  username?: string;
  password?: string;
  geo?: string;
  maxRequestsPerMinute?: number;
}

export interface ProxyCheckResult {
  total: number;
  healthy: number;
  unhealthy: number;
}

export interface ProxyCountryStats {
  country: string;
  total: number;
  healthy: number;
  activeReservations: number;
  totalUsed: number;
  fallbackAssignments: number;
  activeLocalEndpoints: number;
}

export interface ProxyRoutingPreset {
  id: string;
  name: string;
  randomByCountry: boolean;
  country?: string;
  fallback?: ProxyRoutingFallback;
  createdAt: string;
}

export interface LocalProxyGatewayStats {
  activeEndpoints: number;
  activeConnections?: number;
  totalConnections?: number;
  bytesRelayed?: number;
  listenerAddr?: string;
  multiplexed?: boolean;
  endpointCreations: number;
  endpointReuses: number;
  authFailures: number;
  upstreamFailures: number;
  lastError?: string;
}

export type WebSocketEventType = 'created' | 'handshake' | 'frame_sent' | 'frame_received' | 'closed' | 'error';

export interface WebSocketLog {
  flowId: string;
  stepIndex: number;
  requestId: string;
  url: string;
  eventType: WebSocketEventType;
  direction?: string;
  opcode?: number;
  payloadSize: number;
  payloadSnippet?: string;
  closeCode?: number;
  closeReason?: string;
  errorMessage?: string;
  timestamp: string;
}

export interface TaskEvent {
  taskId: string;
  status: TaskStatus;
  error?: string;
  log?: LogEntry;
}

export interface TaskLifecycleEvent {
  id: string;
  taskId: string;
  batchId?: string;
  fromState: string;
  toState: string;
  error?: string;
  timestamp: string;
}

export interface QueueMetrics {
  running: number;
  queued: number;
  pending: number;
  totalSubmitted: number;
  totalCompleted: number;
  totalFailed: number;
  totalCancelled: number;
  totalRetried: number;
  runningProxied: number;
  proxyConcurrencyLimit: number;
  persistenceQueueDepth: number;
  persistenceQueueCapacity: number;
  persistenceBatchSize: number;
  avgStepDurationMs: number;
  workerUtilizationPercent: number;
  lastUpdated: string;
}

export interface StepLog {
  taskId: string;
  stepIndex: number;
  action: string;
  selector?: string;
  value?: string;
  snapshotId?: string;
  errorCode?: string;
  errorMsg?: string;
  durationMs: number;
  startedAt: string;
}

export interface Schedule {
  id: string;
  name: string;
  cronExpr: string;
  flowId: string;
  url: string;
  proxy: ProxyConfig;
  priority: number;
  tags?: string[];
  enabled: boolean;
  lastRunAt?: string;
  nextRunAt?: string;
  createdAt: string;
  updatedAt: string;
}

export interface CaptchaConfig {
  id: string;
  provider: string;
  apiKey: string;
  enabled: boolean;
  balance?: number;
  createdAt: string;
  updatedAt: string;
}

export interface VisualBaseline {
  id: string;
  name: string;
  taskId?: string;
  url: string;
  screenshotPath: string;
  width: number;
  height: number;
  createdAt: string;
}

export interface VisualDiff {
  id: string;
  baselineId: string;
  taskId: string;
  screenshotPath: string;
  diffImagePath: string;
  diffPercent: number;
  pixelCount: number;
  threshold: number;
  passed: boolean;
  width: number;
  height: number;
  createdAt: string;
}

export type AlertSeverity = 'info' | 'warning' | 'critical';

export interface AlertRule {
  id: string;
  name: string;
  description: string;
  metric: string;
  condition: string;
  threshold: number;
  window_secs: number;
  cooldown_secs: number;
  severity: AlertSeverity;
  enabled: boolean;
  webhook_url?: string;
  createdAt: string;
}

export interface AlertFiring {
  id: string;
  rule_id: string;
  rule_name: string;
  severity: AlertSeverity;
  value: number;
  threshold: number;
  fired_at: string;
  resolved_at?: string;
  notified: boolean;
}

export interface Alert {
  ruleId: string;
  ruleName: string;
  description: string;
  severity: AlertSeverity;
  timestamp: string;
  metric: string;
  condition: string;
  threshold: number;
  value: number;
}


export type PluginHookPoint = 'pre_execute' | 'post_execute' | 'on_error';

export interface PluginActionSpec {
  name: string;
  description?: string;
  selector_required?: boolean;
  value_required?: boolean;
}

export interface PluginInfo {
  id: string;
  name: string;
  version: string;
  description?: string;
  type: 'process' | 'builtin';
  entrypoint?: string;
  actions: PluginActionSpec[];
  hooks: PluginHookPoint[];
  capabilities: string[];
  timeout_ms?: number;
  source?: string;
  loadedAt: string;
  status?: PluginRuntimeStatus;
}

export interface PluginRuntimeStatus {
  running: boolean;
  restarts: number;
  lastError?: string;
}

export interface PluginStatus {
  dir: string;
  plugins: PluginInfo[];
  errors: string[];
}

export interface BrowserProfileSeedConfig {
  seedIsolatedHistory: boolean;
  seedFullProfile: boolean;
  defaultBrowserProfile: string;
}

export interface BrowserProfile {
  id: string;
  name: string;
  isDefault: boolean;
  entryCount: number;
  cookieCount: number;
  sizeBytes: number;
  hasHistory: boolean;
  hasCookies: boolean;
  hasStorage: boolean;
  hasFullSnapshot: boolean;
  manualOpen: boolean;
  manualPid?: number;
  manualUrl?: string;
  createdAt: string;
  updatedAt: string;
}

export interface BrowserHistoryEntry {
  url: string;
  title?: string;
  visitCount: number;
  typedCount?: number;
  lastVisitAt: string;
  source?: string;
}

export interface BrowserHistoryList {
  profileId: string;
  profileName: string;
  entries: BrowserHistoryEntry[];
  total: number;
}

export interface ManualBrowserStatus {
  running: boolean;
  profileId?: string;
  profileName?: string;
  pid?: number;
  url?: string;
  proxyServer?: string;
  startedAt?: string;
}

export interface BrowserProfileImportResult {
  profileId: string;
  format: string;
  mode: string;
  importedEntries: number;
  totalEntries: number;
  importedCookies: number;
  appliedFullProfile: boolean;
}

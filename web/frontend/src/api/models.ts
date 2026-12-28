import { launcherFetch } from "@/api/http"
import { refreshGatewayState } from "@/store/gateway"

// API client for model list management.

export interface ModelInfo {
  index: number
  model_name: string
  provider?: string
  model: string
  api_base?: string
  api_key: string
  api_keys?: string[]
  api_key_count?: number
  // Update-only: indexes of stored keys to keep while api_keys appends new ones.
  api_keys_keep?: number[]
  proxy?: string
  auth_method?: string
  // Optional per-model input context size in tokens.
  context_window?: number
  // Percentage at which chats with this model are summarized. 0 or missing: the
  // setting for all models.
  summarize_token_percent?: number
  // Optional per-model output limit. Overrides agents.defaults.max_tokens.
  max_tokens?: number
  // Advanced fields
  connect_mode?: string
  workspace?: string
  rpm?: number
  max_tokens_field?: string
  request_timeout?: number
  thinking_level?: string
  tool_schema_transform?: string
  streaming?: {
    enabled?: boolean
  }
  extra_body?: Record<string, unknown>
  custom_headers?: Record<string, string>
  input_cost_per_million?: number
  output_cost_per_million?: number
  currency?: string
  // Meta
  enabled: boolean
  available: boolean
  status: "available" | "unconfigured" | "unreachable"
  is_default: boolean
  is_virtual: boolean
  default_model_allowed?: boolean
}

export interface ModelProviderOption {
  id: string
  display_name?: string
  icon_slug?: string
  domain?: string
  default_api_base: string
  empty_api_key_allowed: boolean
  create_allowed: boolean
  default_model_allowed: boolean
  supports_fetch?: boolean
  default_auth_method?: string
  auth_method_locked?: boolean
  local?: boolean
  priority?: number
  common_models?: string[]
  aliases?: string[]
}

interface ModelsListResponse {
  models: ModelInfo[]
  total: number
  default_model: string
  default_provider: string
  fallback_chain: string[]
  provider_options: ModelProviderOption[]
}

export interface ModelReferenceRename {
  from: string
  to: string
  default: boolean
  fallback: boolean
  agents?: string[]
}

export interface ModelReferenceCleanup {
  model: string
  agents: string[]
}

export interface ModelActionResponse {
  status: string
  index?: number
  default_model?: string
  fallback_chain?: string[]
  enabled?: boolean
  reference_rename?: ModelReferenceRename
  reference_cleanup?: ModelReferenceCleanup
  api_key_reused?: boolean
  applied?: boolean
  pending_agents?: string[]
  gateway_unavailable?: boolean
  warnings?: string[]
  message?: string
  restart_required?: boolean
}

export interface DefaultChain {
  default_model: string
  fallback_chain: string[]
}

const BASE_URL = ""

async function request<T>(path: string, options?: RequestInit): Promise<T> {
  const res = await launcherFetch(`${BASE_URL}${path}`, options)
  if (!res.ok) {
    let detail = ""
    try {
      detail = await res.text()
    } catch {
      // ignore
    }
    throw new Error(detail || `API error: ${res.status} ${res.statusText}`)
  }
  return res.json() as Promise<T>
}

export async function getModels(): Promise<ModelsListResponse> {
  return request<ModelsListResponse>("/api/models")
}

export async function addModel(
  model: Partial<ModelInfo>,
): Promise<ModelActionResponse> {
  return request<ModelActionResponse>("/api/models", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(model),
  })
}

export async function updateModel(
  index: number,
  model: Partial<ModelInfo>,
): Promise<ModelActionResponse> {
  return request<ModelActionResponse>(`/api/models/${index}`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(model),
  })
}

export async function deleteModel(index: number): Promise<ModelActionResponse> {
  return request<ModelActionResponse>(`/api/models/${index}`, {
    method: "DELETE",
  })
}

// Name-based endpoints keep edits and deletes stable even if another client
// adds or removes models (which shifts list indices) before the request lands.
export async function updateModelByName(
  modelName: string,
  model: Partial<ModelInfo>,
): Promise<ModelActionResponse> {
  return request<ModelActionResponse>(
    `/api/models/by-name/${encodeURIComponent(modelName)}`,
    {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(model),
    },
  )
}

export async function deleteModelByName(
  modelName: string,
): Promise<ModelActionResponse> {
  return request<ModelActionResponse>(
    `/api/models/by-name/${encodeURIComponent(modelName)}`,
    {
      method: "DELETE",
    },
  )
}

export async function setModelEnabled(
  modelName: string,
  enabled: boolean,
): Promise<ModelActionResponse> {
  return request<ModelActionResponse>(
    `/api/models/enabled/${encodeURIComponent(modelName)}`,
    {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ enabled }),
    },
  )
}

export async function setDefaultModel(
  modelName: string,
): Promise<ModelActionResponse> {
  const response = await request<ModelActionResponse>("/api/models/default", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ model_name: modelName }),
  })

  await refreshGatewayState()
  return response
}

export async function getDefaultChain(): Promise<DefaultChain> {
  return request<DefaultChain>("/api/models/default-chain")
}

export async function updateDefaultChain(
  payload: DefaultChain,
): Promise<DefaultChain> {
  return request<DefaultChain>("/api/models/default-chain", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  })
}

export interface TestModelResponse {
  success: boolean
  latency_ms: number
  status: string
  error?: string
}

export async function testModel(index: number): Promise<TestModelResponse> {
  return request<TestModelResponse>(`/api/models/${index}/test`, {
    method: "POST",
  })
}

export interface TestModelInlineRequest {
  provider: string
  model: string
  api_base?: string
  api_key?: string
  proxy?: string
  auth_method?: string
  model_index?: number
}

export async function testModelInline(
  params: TestModelInlineRequest,
): Promise<TestModelResponse> {
  return request<TestModelResponse>("/api/models/test-inline", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  })
}

export interface UpstreamModel {
  id: string
  owned_by?: string
  context_window?: number
  extra?: Record<string, unknown>
}

export interface FetchModelsRequest {
  provider: string
  api_key?: string
  api_base?: string
  proxy?: string
  model_index?: number
}

export interface FetchModelsResponse {
  models: UpstreamModel[]
  total: number
}

export async function fetchUpstreamModels(
  req: FetchModelsRequest,
): Promise<FetchModelsResponse> {
  return request<FetchModelsResponse>("/api/models/fetch", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  })
}

// --- Model Catalog API ---

export interface CatalogModel {
  id: string
  owned_by?: string
  context_window?: number
  extra?: Record<string, unknown>
}

export interface CatalogEntry {
  id: string
  provider: string
  api_base: string
  api_key_mask: string
  models: CatalogModel[]
  fetched_at: string
  // Computed by the backend: whether a model added from this catalog can reuse
  // credentials already configured for the same provider + API base.
  has_stored_key?: boolean
  stored_key_mask?: string
  stored_key_model?: string
}

interface CatalogListResponse {
  entries: CatalogEntry[]
  total: number
}

export async function getCatalogs(): Promise<CatalogListResponse> {
  return request<CatalogListResponse>("/api/models/catalog")
}

export async function deleteCatalog(id: string): Promise<void> {
  await request<Record<string, never>>(
    `/api/models/catalog/${encodeURIComponent(id)}`,
    {
      method: "DELETE",
    },
  )
}

export type { ModelsListResponse }

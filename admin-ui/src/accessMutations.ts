import { getLanguage, t, translate, type Language } from "./i18n";
import {
  ApiError, getAccessProfile, putAccessProfile, getClientAccess, putClientAccess, getClientAccessOperation, revokeConnectionAccess,
  type AccessProfile, type ClientInventoryItem, type ClientAccessRequest, type ClientAccessOperation, type ClientAccessConstraints,
} from "./api";
import { resolveAccessLevel, type AccessLevel, type AccessRole, type ConnectionProfilePatch } from "./accessLevels";

export type AccessSnapshot = { clientId: string; profileId: string | null; role: string; appliedRevision: number; operationId: string };
export type AccessMutationApi = {
  getClientAccess: typeof getClientAccess;
  putClientAccess: typeof putClientAccess;
  getClientAccessOperation: typeof getClientAccessOperation;
  revokeConnectionAccess: typeof revokeConnectionAccess;
  putAccessProfile: typeof putAccessProfile;
  getAccessProfile: typeof getAccessProfile;
};
const defaultApi: AccessMutationApi = { getClientAccess, putClientAccess, getClientAccessOperation, revokeConnectionAccess, putAccessProfile, getAccessProfile };

function mutationOutcomeUnknown(error: unknown): boolean {
  return !(error instanceof ApiError) || error.status < 400 || error.status >= 500 || error.status === 408 || error.status === 499;
}
export class AccessMutationError extends Error {
  readonly rollbackFailed = false;
  readonly outcomeUnknown: boolean;
  readonly refreshRequired: boolean;
  readonly originalError: unknown;
  readonly requestKey?: string;
  constructor(message: string, originalError: unknown, requestKey?: string) {
    super(message); this.name = "AccessMutationError"; this.originalError = originalError;
    this.outcomeUnknown = mutationOutcomeUnknown(originalError);
    this.refreshRequired = this.outcomeUnknown || (originalError instanceof ApiError && [409, 412, 428].includes(originalError.status));
    this.requestKey = requestKey;
  }
}
export type PendingAccessChange = { clientId: string; action: "change" | "revoke"; request: ClientAccessRequest };
const pendingPrefix = "gptadmin.pending-access.";
export function pendingAccessChange(clientId: string): PendingAccessChange | null {
  const raw = localStorage.getItem(pendingPrefix + encodeURIComponent(clientId));
  if (!raw) return null;
  try {
    const value = JSON.parse(raw) as PendingAccessChange;
    return value.clientId === clientId && ["change", "revoke"].includes(value.action) &&
      typeof value.request?.request_key === "string" && Number.isSafeInteger(value.request.binding_revision) && value.request.confirm === true ? value : null;
  } catch { return null; }
}
function rememberPending(value: PendingAccessChange): void {
  // Save the idempotency key before sending. A reload must preserve the identity
  // of an uncertain operation; no credentials are stored here.
  localStorage.setItem(pendingPrefix + encodeURIComponent(value.clientId), JSON.stringify(value));
}
function clearPending(clientId: string): void { localStorage.removeItem(pendingPrefix + encodeURIComponent(clientId)); }

export function accessResultConnection(connection: ClientInventoryItem, result: ClientAccessOperation): ClientInventoryItem {
  const current = result.current_access;
  if (result.client_id !== connection.id || current.client_id !== connection.id) throw new ApiError(502, t("accessMutation.the-result-is-for-a"));
  return { ...connection, ...(typeof current.alias === "string" ? { bootstrap_label: current.alias } : {}), profile_id: current.profile_id || null, role: current.role, binding_revision: current.binding_revision,
    access_mode: current.access_mode, status: current.state, ...(current.state === "revoked" ? { revoked_at: result.applied_at } : {}) };
}
function validateOperation(result: ClientAccessOperation, pending: PendingAccessChange, language: Language): ClientAccessOperation {
  if (result.request_key !== pending.request.request_key || result.client_id !== pending.clientId) throw new ApiError(502, translate(language, "accessMutation.the-server-returned-a-result"));
  const input = pending.request;
  if (input.alias !== undefined) {
    const before = result.previous_access, after = result.access;
    if (before.binding_revision !== input.binding_revision || after.binding_revision !== before.binding_revision ||
      after.client_id !== before.client_id || after.kind !== before.kind || after.role !== before.role || after.profile_id !== before.profile_id ||
      after.profile_version !== before.profile_version || after.state !== before.state || after.access_mode !== before.access_mode ||
      typeof result.current_access.alias !== "string" || (!result.replayed && input.alias && result.current_access.alias !== input.alias) ||
      result.current_access.binding_revision < after.binding_revision) {
      throw new ApiError(502, translate(language, "accessMutation.the-server-did-not-confirm"));
    }
    return result;
  }
  if (result.previous_access.binding_revision !== input.binding_revision || result.access.binding_revision !== input.binding_revision + 1 || result.current_access.binding_revision < result.access.binding_revision) throw new ApiError(502, translate(language, "accessMutation.the-server-did-not-confirm-2"));
  if (pending.action === "revoke" && result.access.state !== "revoked") throw new ApiError(502, translate(language, "accessMutation.the-server-did-not-confirm-3"));
  if (input.level) {
    if (!result.profile || result.profile.id !== result.access.profile_id || result.profile.version !== result.access.profile_version) throw new ApiError(502, translate(language, "accessMutation.the-result-does-not-match"));
    const role = input.level === "owner" ? "owner" : "client";
    if (result.access.role !== role || (!input.constraints && result.access.profile_id !== input.profile_id)) throw new ApiError(502, translate(language, "accessMutation.the-server-saved-a-different"));
    if (!input.constraints && input.level !== "custom") resolveAccessLevel(input.level as AccessLevel, [result.profile], language);
    if (input.constraints?.allowed_targets && JSON.stringify([...input.constraints.allowed_targets].sort()) !== JSON.stringify([...result.profile.allowed_targets].sort())) throw new ApiError(502, translate(language, "accessMutation.the-server-did-not-confirm-4"));
    for (const field of ["read_roots", "write_roots"] as const) {
      if (input.constraints && Object.hasOwn(input.constraints, field) && JSON.stringify(input.constraints[field] ?? null) !== JSON.stringify(result.profile[field] ?? null)) throw new ApiError(502, translate(language, "accessMutation.the-server-did-not-confirm-5"));
    }
  }
  return result;
}
async function submitPending(pending: PendingAccessChange, api: AccessMutationApi): Promise<ClientAccessOperation> {
  const language = getLanguage();
  rememberPending(pending);
  try {
    const mutate = pending.action === "revoke" ? api.revokeConnectionAccess : api.putClientAccess;
    const result = validateOperation(await mutate(pending.clientId, pending.request), pending, language);
    clearPending(pending.clientId); return result;
  } catch (error) {
    if (!mutationOutcomeUnknown(error)) {
      clearPending(pending.clientId);
      throw new AccessMutationError(error instanceof Error ? error.message : t("accessMutation.the-server-rejected-the-change"), error, pending.request.request_key);
    }
    // Recovery is a read. Never compensate an unknown outcome or silently send
    // a new mutation key after a connection loss.
    try {
      const result = validateOperation(await api.getClientAccessOperation(pending.clientId, pending.request.request_key), pending, language);
      clearPending(pending.clientId); return result;
    } catch {
      throw new AccessMutationError(t("accessMutation.the-operation-result-is-not"), error, pending.request.request_key);
    }
  }
}
export async function recoverAccessChange(clientId: string, api: AccessMutationApi = defaultApi): Promise<ClientAccessOperation> {
  const pending = pendingAccessChange(clientId);
  if (!pending) throw new Error(t("accessMutation.there-is-no-saved-unfinished"));
  const language = getLanguage();
  const result = validateOperation(await api.getClientAccessOperation(clientId, pending.request.request_key), pending, language);
  clearPending(clientId); return result;
}
export async function retryAccessChange(clientId: string, api: AccessMutationApi = defaultApi): Promise<ClientAccessOperation> {
  const pending = pendingAccessChange(clientId);
  if (!pending) throw new Error(t("accessMutation.there-is-no-saved-unfinished"));
  return submitPending(pending, api);
}
async function requireCurrentCapability(connection: ClientInventoryItem, level: string | null, api: AccessMutationApi): Promise<void> {
  if (pendingAccessChange(connection.id)) throw new Error(t("accessMutation.check-the-saved-operation-for"));
  if (!connection.role || !["client", "admin", "owner"].includes(connection.role)) throw new Error(t("accessMutation.the-server-did-not-return"));
  if (connection.binding_revision === undefined) throw new Error(t("accessMutation.the-server-did-not-return-2"));
  let capabilities = connection.capabilities;
  if (!capabilities) {
    const fresh = await api.getClientAccess(connection.id);
    if (fresh.access.binding_revision !== connection.binding_revision) throw new ApiError(412, t("accessMutation.the-connection-has-changed-refresh"));
    capabilities = fresh.capabilities;
  }
  if (!capabilities.atomic_access) throw new Error(t("accessMutation.atomic-access-changes-are-currently"));
  if (level && !capabilities.allowed_levels.includes(level)) throw new Error(capabilities.unavailable_reasons[level] || capabilities.unavailable_reasons.change || t("accessMutation.this-access-level-requires-reconnecting"));
  if (level === null && !capabilities.can_revoke_connection) throw new Error(t("accessMutation.the-server-does-not-allow"));
}
export function undoSnapshot(result: ClientAccessOperation): AccessSnapshot {
  return { clientId: result.client_id, profileId: result.previous_access.profile_id || null, role: result.previous_access.role,
    appliedRevision: result.access.binding_revision, operationId: result.operation_id };
}
export function snapshotAccess(connection: ClientInventoryItem): AccessSnapshot {
  if (!connection.role || !["client", "admin", "owner"].includes(connection.role) || connection.binding_revision === undefined) throw new Error(t("accessMutation.the-server-did-not-return-3"));
  return { clientId: connection.id, profileId: connection.profile_id, role: connection.role, appliedRevision: connection.binding_revision, operationId: "" };
}
export type ChangeAccessLevelInput = {
  connection: ClientInventoryItem; level: AccessLevel; profiles: readonly AccessProfile[]; customProfileId?: string; knownTargets?: readonly string[];
};
export type AccessChangeResult = { connection: ClientInventoryItem; profile: AccessProfile; undo: AccessSnapshot };
export type EnsureAccessLevelInput = Omit<ChangeAccessLevelInput, "connection">;
/** Issuance/consent may resolve a profile without changing an existing binding. */
export async function ensureAccessLevelProfile(input: EnsureAccessLevelInput, api: AccessMutationApi = defaultApi): Promise<{ profile: AccessProfile; role: AccessRole }> {
  const language = getLanguage();
  const resolved = resolveAccessLevel(input.level, input.profiles, language, input.customProfileId, input.knownTargets);
  let profile = resolved.profile;
  if (resolved.needsCreate) {
    try { profile = (await api.putAccessProfile(profile, "*")).value; }
    catch (error) {
      if (!(error instanceof ApiError) || ![409, 412].includes(error.status)) throw error;
      profile = (await api.getAccessProfile(profile.id)).value;
    }
    profile = resolveAccessLevel(input.level, [profile], language, input.customProfileId, input.knownTargets).profile;
  }
  return { profile, role: resolved.role };
}
function checkedChange(connection: ClientInventoryItem, result: ClientAccessOperation): AccessChangeResult {
  if (!result.profile) throw new ApiError(502, t("accessMutation.the-server-did-not-return-4"));
  if (result.current_access.binding_revision !== result.access.binding_revision) throw new AccessMutationError(t("accessMutation.the-operation-completed-then-access"), new ApiError(409, t("accessMutation.the-connection-has-changed-refresh")));
  return { connection: accessResultConnection(connection, result), profile: result.profile, undo: undoSnapshot(result) };
}
export async function changeAccessLevel(input: ChangeAccessLevelInput, api: AccessMutationApi = defaultApi): Promise<AccessChangeResult> {
  const language = getLanguage();
  await requireCurrentCapability(input.connection, input.level, api);
  const resolved = resolveAccessLevel(input.level, input.profiles, language, input.customProfileId, input.knownTargets);
  const request: ClientAccessRequest = { level: input.level, profile_id: resolved.profile.id, profile_version: resolved.profile.version,
    binding_revision: input.connection.binding_revision!, request_key: crypto.randomUUID(), confirm: true,
    ...(resolved.needsCreate && input.level === "worker" ? { preset_targets: resolved.profile.allowed_targets } : {}) };
  const result = await submitPending({ clientId: input.connection.id, action: "change", request }, api);
  return checkedChange(input.connection, result);
}
export async function changeAccessScope(connection: ClientInventoryItem, profile: AccessProfile, patch: ConnectionProfilePatch, api: AccessMutationApi = defaultApi): Promise<AccessChangeResult> {
  await requireCurrentCapability(connection, "custom", api);
  const constraints: ClientAccessConstraints = {
    ...(Object.hasOwn(patch, "allowed_targets") ? { allowed_targets: patch.allowed_targets } : {}),
    ...(Object.hasOwn(patch, "read_roots") ? { read_roots: patch.read_roots ?? null } : {}),
    ...(Object.hasOwn(patch, "write_roots") ? { write_roots: patch.write_roots ?? null } : {}),
  };
  const request: ClientAccessRequest = { level: "custom", profile_id: profile.id, profile_version: profile.version,
    binding_revision: connection.binding_revision!, request_key: crypto.randomUUID(), confirm: true, constraints };
  return checkedChange(connection, await submitPending({ clientId: connection.id, action: "change", request }, api));
}
export async function restoreAccess(snapshot: AccessSnapshot, currentConnection: ClientInventoryItem, api: AccessMutationApi = defaultApi): Promise<ClientInventoryItem> {
  if (snapshot.clientId !== currentConnection.id || !snapshot.operationId) throw new Error(t("accessMutation.there-is-no-confirmed-operation"));
  if (pendingAccessChange(currentConnection.id)) throw new Error(t("accessMutation.check-the-saved-operation-first"));
  if (snapshot.appliedRevision !== currentConnection.binding_revision) throw new AccessMutationError(t("accessMutation.access-changed-again-after-the"), new ApiError(412, t("accessMutation.the-connection-has-changed-refresh")));
  const request: ClientAccessRequest = { undo_of: snapshot.operationId, binding_revision: snapshot.appliedRevision, request_key: crypto.randomUUID(), confirm: true };
  const result = await submitPending({ clientId: currentConnection.id, action: "change", request }, api);
  return accessResultConnection(currentConnection, result);
}
export async function revokeAccessConnection(connection: ClientInventoryItem, api: AccessMutationApi = defaultApi): Promise<ClientInventoryItem> {
  await requireCurrentCapability(connection, null, api);
  const request: ClientAccessRequest = { binding_revision: connection.binding_revision!, request_key: crypto.randomUUID(), confirm: true };
  const result = await submitPending({ clientId: connection.id, action: "revoke", request }, api);
  return { ...accessResultConnection(connection, result), standby_warning: result.standby_warning };
}


export async function renameOAuthConnection(connection: ClientInventoryItem, alias: string, api: AccessMutationApi = defaultApi): Promise<ClientInventoryItem> {
  const request: ClientAccessRequest = {
    alias: alias.trim(), expected_alias: connection.bootstrap_label ?? "",
    binding_revision: connection.binding_revision!, request_key: crypto.randomUUID(), confirm: true,
  };
  if (!connection.capabilities?.can_rename_connection || connection.binding_revision === undefined || pendingAccessChange(connection.id)) {
    throw new Error(t("accessMutation.renaming-is-unavailable-refresh-the"));
  }
  return accessResultConnection(connection, await submitPending({ clientId: connection.id, action: "change", request }, api));
}

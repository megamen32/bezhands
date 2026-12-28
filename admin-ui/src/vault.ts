export type SecretItem = {
  secret_ref: string; name?: string; label: string; scope?: string[]; account?: string; created_at: string;
  visibility: "profile" | "shared" | "sets" | "decoy" | "chat"; profile_id?: string; sets?: string[]; source?: string; sync_problem?: string;
};
export type VaultState = { items?: SecretItem[]; sets?: Record<string, string> };
export type VaultFields = Record<string, string | boolean | number | string[]>;

/** Throws the HTTP status: a page decides what a refusal means there. */
export async function vault<T = VaultState>(action: string, fields: VaultFields = {}): Promise<T> {
  const response = await fetch("/admin/api/secrets", {
    method: "POST", cache: "no-store", credentials: "same-origin", redirect: "error",
    headers: { "Content-Type": "application/json" }, body: JSON.stringify({ action, ...fields }),
  });
  if (!response.ok) throw response.status;
  return response.json();
}

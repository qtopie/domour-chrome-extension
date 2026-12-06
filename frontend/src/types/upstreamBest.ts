export interface BestUpstreamStatus {
  best: string;
  best_host: string;
  ok: boolean;
}

export function formatBestUpstreamBadge(status: BestUpstreamStatus | null): string | null {
  if (!status) return null;
  if (status.ok && status.best_host) {
    return `best: ${status.best_host}`;
  }
  return "best: unavailable";
}

export function hasPacContentChanged(previous: string | null, next: string): boolean {
  if (!next) return false;
  if (previous === null) return true;
  return previous !== next;
}

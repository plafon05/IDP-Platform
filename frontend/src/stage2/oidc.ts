import { InMemoryWebStorage, UserManager, WebStorageStateStore } from 'oidc-client-ts';

export type AuthConfig = { organization_time_zone?: string } &
  ({ mode: 'LOCAL' } | { mode: 'OIDC'; authority: string; client_id: string; scope: string });

let manager: UserManager | undefined;
export function oidcClient(config: Extract<AuthConfig, { mode: 'OIDC' }>) {
  manager ??= new UserManager({
    authority: config.authority,
    client_id: config.client_id,
    scope: config.scope,
    redirect_uri: location.origin + '/oidc/callback',
    response_type: 'code',
    stateStore: new WebStorageStateStore({ store: sessionStorage }),
    userStore: new WebStorageStateStore({ store: new InMemoryWebStorage() }),
    automaticSilentRenew: false,
    monitorSession: false,
    loadUserInfo: false,
  });
  return manager;
}

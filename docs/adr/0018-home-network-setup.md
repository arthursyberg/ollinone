# Choose Home Network access or a Tunnel

Supersedes ADR 0012 for browser access and first-run setup. Existing Tunnel domains, token sealing, repair and domain changes continue to work. Upgrade defaults local access to off for every saved Tunnel.

Caddy terminates HTTPS on 443 with its internal issuer and persists the CA in caddy-data. The private admin socket returns the public root for enrollment. Caddy never installs trust on the host. HTTP on 80 starts enrollment from home. Verify the root independently before installing it. Trusting a CA permits it to issue certificates for other sites too. Protect the Core and remove the root from devices when retiring it.

The Hub accepts first-run writes only at the local HTTPS door from a Home Network address. Caddy replaces client forwarding metadata. A Tunnel is never a Home Network connection. The setup claim is a secure, HTTP-only browser cookie. Restore and creating a new household require it. Apps discover the issuer on the existing private HTTP listener.

## Integration points

* `router.DoorLocal` identifies local HTTPS. `router.DoorCore` is the HTTP bootstrap and existing Tunnel Repair listener. `router.DoorTunnel` is the unpublished Cloudflare listener. `homenet.Policy` supplies the same ranges to the Hub and local App routes.
* `POST /api/v1/setup/local` selects local-only access and claims setup. `POST /api/v1/setup/tunnel` accepts the token and an optional `local` boolean for both routes. The one-time setup link stays on local HTTPS.
* `tunnel.Status.Local` and `tunnel.Settings.Local` carry local reachability. Domainless access has an empty domain and no token. It uses HubName and AppDomain. Both routes use the configured domain for the issuer and App addresses. Publish local records for these names before using the local route.

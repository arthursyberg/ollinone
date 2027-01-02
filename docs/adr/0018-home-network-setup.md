# Choose Home Network access or a Tunnel

Supersedes ADR 0012 for browser access and first-run setup. Existing Tunnel domains, token sealing, repair and domain changes continue to work. Upgrade defaults local access to off for every saved Tunnel.

Caddy terminates HTTPS on 443 with its internal issuer and persists the CA in caddy-data. The private admin socket returns the public root for enrollment. Caddy never installs trust on the host. HTTP on 80 starts enrollment from home. Verify the root independently before installing it. Trusting a CA permits it to issue certificates for other sites too. Protect the Core and remove the root from devices when retiring it.

The Hub accepts first-run writes only at the local HTTPS door from a Home Network address. Caddy replaces client forwarding metadata. A Tunnel is never a Home Network connection. The setup claim is a secure, HTTP-only browser cookie. Restore and creating a new household require it. Apps discover the issuer on the existing private HTTP listener.

## Integration points

* `router.DoorLocal` identifies local HTTPS. `router.DoorCore` is the HTTP bootstrap and existing Tunnel Repair listener. `router.DoorTunnel` is the unpublished Cloudflare listener. `homenet.Policy` supplies the same ranges to the Hub and local App routes.
* `POST /api/v1/setup/local` selects local-only access and claims setup. `POST /api/v1/setup/tunnel` accepts the token and an optional `local` boolean for both routes. The one-time setup link stays on local HTTPS.
* `tunnel.Status.Local` and `tunnel.Settings.Local` carry local reachability. Domainless access has an empty domain and no token. It uses HubName and AppDomain. Both routes use the configured domain for the issuer and App addresses. Publish local records for these names before using the local route.

## Adding a canonical domain

An Admin can upgrade local HTTPS after setup. The Home Network resolver
serves the Hub and wildcard with a 30-second TTL. The Admin installs
the records generated for that resolver. No public address record or
inbound HTTP port is required for issuance.

The Hub uses Let's Encrypt ACME DNS-01 with one delegated acme-dns TXT
record. It verifies the wildcard, key and chain before saving the new
domain and ending old-domain sessions in one transaction. The account
key, delegation and certificate key are sealed together. Caddy loads
the chain and key over its private socket with config persistence off.
Only an actual Tunnel token enables Tunnel routes. The original local
Hub name keeps its local CA for recovery.

Renewal runs at startup and hourly once two thirds of the certificate
lifetime have passed. A failed order keeps the working route and is
retried on the next check. A Hub Restore discards the backup's private
delegation when adopting the fresh Core's chosen access settings.

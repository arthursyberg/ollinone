# Ingress Repair, only at home, can turn on Local access

A Hub that chose the Tunnel alone has no way in when its tunnel, Cloudflare
account or internet connection is gone: Tunnel Repair needs a tunnel that
connects. Ingress Repair keeps Tunnel Repair as it was and adds a second way
back. With the recovery code from the Recovery Kit, an Admin turns on Local
access from the same page.

Each Ingress has its own repair, `POST /api/v1/ingress-repair/<ingress>` (the
Tunnel's keeps its older address, `/tunnel-repair`). Every one goes through the
same door: local HTTPS (ADR 0018), a Home Network client, every remote Ingress
down past the threshold, and the recovery code, whose wrong guesses share one
count. A request through the Tunnel is refused even with the right code. An
Ingress added later registers its repair behind that door, and, if it is
remote, counts in `repairOpen`.

Local access comes up at the domain the Hub has, so the issuer, sessions and
App addresses do not change. It is kept only if the Core's own HTTPS answers
for the Hub and every App; otherwise it goes off again. It stays on once the
Tunnel is back, and a Tunnel Repair finished later does not turn it off.

The recovery code also resets the Admin (ADR 0022), so no repair takes it over
plain HTTP, Tunnel Repair included. This changes ADR 0012, which served repair
at the Core's own address. That address now only shows whether repair is open
and how to trust the Core, as in first-run setup, and has nothing to type into.
Caddy's local HTTPS listener always runs and its certificate authority needs no
internet, so this works with every route down, and with Local access off: local
HTTPS then serves the repair and nothing else of the Hub.

The cost is that a device which never trusted the Core must be enrolled before
a repair, and that a Core whose `compose.yaml` predates Local access must be
upgraded with `core/upgrade/upgrade.sh` so that it publishes port 443.

We considered keeping HTTP and ending the code's power to reset the Admin once
it was used for a repair. Rejected: whoever read the code on the wire could use
it first, and a household would lose its way back in.

A Hub with Local access only has no remote Ingress to lose, so Ingress Repair
never opens there.

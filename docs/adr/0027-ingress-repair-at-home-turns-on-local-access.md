# Ingress Repair, only at home, can turn on Local access

A Hub that chose the Tunnel alone has no way in when its tunnel, Cloudflare
account or internet connection is gone: Tunnel Repair needs a tunnel that
connects. Ingress Repair keeps Tunnel Repair as it was and adds a second way
back. With the recovery code from the Recovery Kit, an Admin turns on Local
access from the same page.

Each Ingress has its own repair, `POST /api/v1/ingress-repair/<ingress>` (the
Tunnel's keeps its older address, `/tunnel-repair`). Every one goes through the
same door: the Core's own address, a Home Network client, every remote Ingress
down past the threshold, and the recovery code, whose wrong guesses share one
count. A request through the Tunnel is refused even with the right code. An
Ingress added later registers its repair behind that door, and, if it is
remote, counts in `repairOpen`.

Local access comes up at the domain the Hub has, so the issuer, sessions and
App addresses do not change. It is kept only if the Core's own HTTPS answers
for the Hub and every App; otherwise it goes off again. It stays on once the
Tunnel is back, and a Tunnel Repair finished later does not turn it off.

The page uses plain HTTP, because a device that does not trust the Core yet has
no other way to reach it. Someone listening on the home network could read the
recovery code, as in Tunnel Repair before. That code also resets the Admin
(ADR 0022), so make a new Recovery Kit after a repair.

A Hub with Local access only has no remote Ingress to lose, so Ingress Repair
never opens there.

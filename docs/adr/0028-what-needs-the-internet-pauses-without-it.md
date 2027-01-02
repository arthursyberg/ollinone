# What needs the internet pauses without it

Homes lose their internet connection for minutes or hours, and it is nobody's fault the Hub could report. Sign-in, Apps and backups at home never need it. What does need it used to fail, each part in its own time, and raise Alerts that an Admin could do nothing about.

The Hub now looks for the internet itself (`internal/internet`): it tries to open a connection to a few addresses it uses anyway, GitHub for the Sources and Cloudflare for the Tunnel, and sends nothing. None answering, twice in a row, is an Internet Outage. During one:

* The Shop keeps listing what was fetched last, also after the Hub restarts, and fetches again as soon as the outage ends. What must fetch answers `offline`.
* A bucket that cannot be reached is paused (`backup_status.paused_since`): no failure, no Alert, not overdue. A job the outage caught halfway is stopped, because restic would retry for a quarter of an hour while every other backup waits. One backup is taken once the bucket answers again. A bucket at home that still answers is backed up to as always.
* The Tunnel being down raises no Alert until the internet has been back for as long as the Tunnel may be down. Ingress Repair still opens, as before: it is how a Hub with only a Tunnel gets Local access, and so a way in, during an outage.
* Every signed-in User sees a notice that the Hub has no internet and that Apps still work at home.

Alerts that were open before the outage stay open. The outage itself is no Alert: an Admin cannot fix it from the Hub, and the notice says it where it matters.

Considered and rejected:

* **Raise the same Alerts later or at a lower severity.** They would still repeat with every outage, and would name the Tunnel or the bucket as the problem.
* **Call it an outage when the Tunnel drops.** A Hub can have no Tunnel, and a Tunnel with a revoked token is a problem of its own.
* **Retry failed backups without telling outages apart.** A bucket with a wrong key would then stay silent.

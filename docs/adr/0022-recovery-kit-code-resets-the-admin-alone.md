# The Recovery Kit's code alone resets the Admin, once its replacement is saved

With one Admin per Hub, a household whose Admin is away or has lost
everything must get back in with only the printed Recovery Kit. At
`/recover`, its recovery code resets that same Admin with a new password,
without the old one. The Kit already holds the backup key, which opens raw
data, so this gives its holder nothing they could not reach before. Signing in
with the password and the code stays for an Admin who lost only their
Passkey or authenticator app.

Recovery has two steps. The first checks the code and hands out a new one.
The second, with the new code typed back, changes everything in one
transaction: password, second factors, sessions, App grants and code. Until
then the paper keeps working, so a closed browser cannot lock the household
out. It signs the Admin in, and Admin screens stay shut until they set up a
Passkey or an authenticator app (ADR 0021). A new Kit made by the signed-in
Admin is confirmed the same way. It takes their password, since a Kit outlives
the session it was made in.

Wrong codes here are refused but not counted. 150 random bits cannot be
guessed, and a counter would let anyone who reaches the Hub keep the holder
out. Tunnel Repair keeps its own count.

A Hub still to be upgraded from several former Admins refuses recovery by
code alone, since the code does not say whose it is. They sign in with a
password and the code, then choose the operator.

The Kit holds the disk recovery key only where the Core manages disk
encryption. `OLLINONE_DISK_ENCRYPTION` says so. It defaults to `core`, because
an installed Core keeps its older `compose.yaml`; `host` leaves the key out even
if a key file is present.

A new Kit keeps the same backup key. Rotating it across Backup Destinations is
separate work.

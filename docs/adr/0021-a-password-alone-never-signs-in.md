# A password alone never signs in

A User signs in with a Passkey, or with a password plus a code from an
authenticator app. The Hub runs both itself. A Passkey counts as both steps,
so the Hub requires the device to check a PIN or biometric and never asks who
made the device. We use `go-webauthn/webauthn` for the protocol instead of
parsing it ourselves.

## Nobody can add the second step with only a password

The easy upgrade would ask a User for their password and then let them set up
an authenticator app. Anyone who knew the password could do that first, so the
password alone would still be enough. A User without a second step therefore
needs one other proof:

- a browser where they are still signed in
- a Sign-in Link from the Admin, used with their password, once, within a day
- for the Admin, the recovery code from the Recovery Kit

The session they get can only set up a Passkey or an authenticator app, sign
out, or finish setup and the Admin upgrade. The Hub enforces this on every
endpoint. It applies equally to sessions from before the upgrade, to Users who
just joined, and to the Admin straight after first-run setup. Setup hands out
a Sign-in Link for the personal User, and one for the Admin when the Hub is
served only through the Tunnel, where the setup session does not reach.

If that browser is closed before a second step is set up, the same proof has to
work again. So a recovery code stays valid until its replacement is typed back,
also when it is used at sign-in with the password. The Admin can make another
Sign-in Link at any time.

The last second step cannot be removed. Resetting a User who lost a device,
or using the recovery code, forgets every Passkey and authenticator app of
theirs and ends all their sessions. A session left on a lost device could
otherwise register a new Passkey.

## A Passkey belongs to one address

The relying party ID is the full name the browser opened, either the Hub's
name under the Admin's domain or its name on the Home Network. We do not use
the parent domain, because Apps live under it and could then ask for the same
Passkeys. The Home Network name counts as temporary: registering there needs
an explicit acceptance, which the API checks too.

After a move to another domain the old Passkeys stay listed as unusable, and
the User registers again after signing in with their authenticator app. Someone
with only a Passkey needs a Sign-in Link or the Recovery Kit. When a canonical domain also serves the Home Network, it is the
permanent name on both routes and needs no warning.

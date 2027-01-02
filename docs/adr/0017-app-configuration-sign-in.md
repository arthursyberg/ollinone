# App configuration has a separate OIDC sign-in

The sole Admin manages the Hub with a login distinct from every personal User.
The Hub refuses personal OIDC sign-in for that login, even for unrestricted Apps.
An App offering configuration at `/admin` registers `/admin/auth/callback` in
`oidc.redirectPaths` and uses the same confidential client and S256 code flow
with scopes `openid profile ollinone:configure`. The Hub requires both the
scope and this exact callback for a configuration login. It refuses offline
access for configuration and checks the current Admin role on token use.
Apps without that callback keep their personal flow.

The proxy cannot inspect App sessions. Apps must verify the signed identity,
check the current subject and role through Hub userinfo on each protected
request and deny access on failure. Only `role=admin` can configure an App.
Confine this role to configuration under `/admin` and exclude personal data
from settings. Require `role=user` for personal pages, APIs, files and exports
and enforce ownership and sharing within the App. Ignore identity headers.
Restrictions apply to personal access even in an existing session.

Official review repeats direct route checks for every release with the Admin,
a permitted User and a restricted User. Include forged headers, stale sessions
and exports. Community Apps may lack this review. Host root access and backup
keys can expose raw data outside the Hub.

## Upgrading a household with combined logins

A combined login is a migration input only. Even with a valid session, it
can only check its session, sign out or finish the upgrade. The Hub checks
the dedicated Admin flag on every configuration grant. This also applies to
older households brought back by Hub Restore.

The household chooses an operator by signing in as that former Admin and
confirming their name on the upgrade screen. Require the current Recovery
Kit code and a new login with a distinct password. Leave the Kit valid for
recovery. Serialise cutovers and recheck the session and Kit before changing
roles. Create the dedicated Admin, turn every combined login into a personal
User, revoke their Hub sessions and clear OIDC grants in one transaction.
This preserves User identifiers, App ownership and Restrictions. All Apps
must sign in again because an old grant may predate role separation.

An interrupted transaction leaves the same upgrade available. If the
transaction committed but the browser lost its response, sign in with the
new Admin credentials and finish two-factor setup under Password and sign-in.

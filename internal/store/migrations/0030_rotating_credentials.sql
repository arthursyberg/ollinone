-- An App held only to be given new credentials. Nothing of its App Data
-- changes, so a Hub that stopped halfway does the rotation again and ends
-- the hold. The phase stays 'preparing', for which an earlier Hub, brought
-- back by a failed Release, opens the App again with the credentials kept.
ALTER TABLE app_holds ADD COLUMN rotating boolean NOT NULL DEFAULT false;

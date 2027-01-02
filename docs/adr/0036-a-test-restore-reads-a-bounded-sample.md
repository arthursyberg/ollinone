# A Test Restore reads a bounded sample, and a skip is not a pass

Every week the Hub proves that each Backup Destination's backups can be read back. Restoring a whole App for that could fill the disk live Apps write to, so a Test Restore brings back one App's databases, its configuration and at most 256 MiB, in 200 files, of its other files, picked at random each time. It goes ahead only with twice the sample's size free.

## Consequences

- Each destination has its own rotation: the App sampled longest ago is next. After a failure the same App is sampled until it reads back, because another App that does says nothing about it.
- A database is counted at its size on disk when it was dumped, which `backup.json` records. Its dump is compressed; for an earlier backup the Hub counts five times the dump.
- When little is free the file sample shrinks to fit, but never below one file, so a pass always means a file came back if the App has any. Databases and configuration are never cut down.
- A skip has columns of its own and raises a Warning. It changes neither the last test that ran nor its Critical Alert, and the destination stays due, so the Hub tries again the next night, with the next App in turn.
- The integrity check needs no scratch space, so it runs, and can fail, even when the restore is then skipped. It reads the repository's structure, not all of its data: damage in data that is not sampled shows only when its turn comes.
- Free space is measured in the scratch volume. The scratch database is on its server's volume, which is taken to be on the same disk, as all of Docker's volumes are by default.
- The containers get the smallest CPU share and idle I/O priority. A scratch database is loaded by a process of the server that Apps use too, so that one process is given low priority instead.

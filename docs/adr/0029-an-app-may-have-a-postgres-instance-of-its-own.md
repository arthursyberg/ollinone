# An App may have a PostgreSQL instance of its own

An App Package may ask for an isolated PostgreSQL instance and for extensions. The servers Apps share ([ADR 0023](0023-apps-run-on-the-postgres-major-they-declare.md)) have only the extensions PostgreSQL ships, and extension code runs inside the server process, where a fault in it stops every App there.

An isolated instance is one more server the Hub runs, as it runs those of other majors: a row in `postgres_servers` that names the App it belongs to, with its own container and volume. Only that App's network has it. Moving, backing up, restoring, Uninstall and Purge work as on any other server, and the instance goes with the App's App Data.

- **Extensions.** Every server offers those PostgreSQL ships and marks trusted, which a database's owner may create. Isolated instances offer pgvector's `vector` too. An App that declares one only isolated instances have gets an instance, asked for or not. Any other extension is refused by name at install or update, before anything changes.
- **One image.** Every isolated instance runs pgvector's image, pinned by digest, whether its App declares `vector` or not. A later version may then declare it without the data moving to an image with another C library, which would break its text indexes.
- **Back to shared.** An App that stops asking keeps its instance, since its data may use what shared servers lack. A rollback does return it: each backup records which databases were isolated, and a restore loads them on a server of the same kind.
- **Who creates extensions.** The App's own role does, never the Hub's: the App controls its database, and a superuser's statement there could be made to run the App's code. pgvector does not mark `vector` trusted, so the Hub's start script does, on isolated instances only. Restores need this as well, because they load a dump as the App's role.

## Considered Options

- **Refusing `vector` unless the package also says `isolated: true`.** Rejected: the Author would fix it by adding the line, and the Admin could do nothing.
- **Running the pgvector image for every server.** Rejected: pgvector would then run in the process that holds other Apps' data and the Hub's, and existing volumes would change C library.
- **Offering untrusted extensions on isolated instances.** Rejected: `dblink`, `postgres_fdw` and `file_fdw` reach past the App's database, to the server's files or the platform's network.

## Consequences

- An isolated instance costs the memory of a PostgreSQL server for each App that has one.
- Supporting another extension, such as PostGIS, means an image that has it next to pgvector, with the same C library.
- Isolated instances sort text by code point (`C.UTF-8`), as the shared servers' Alpine images do in effect, so a move does not change an App's order.
- These images run PostgreSQL as another user than the shared server's image, which makes every file in the socket volume its own when it starts. An isolated instance therefore clears its socket folder before it starts.

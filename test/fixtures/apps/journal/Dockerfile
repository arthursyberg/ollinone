# The SQLite fixture App's image. Build context is this folder, holding the
# binary the harness built beforehand as ./journal (linux, CGO_ENABLED=0).
# The harness builds each fixture App's variants; this one has only the
# working one, whatever FIXTURE_MODE says.
FROM scratch
ARG FIXTURE_MODE=ok
ENV FIXTURE_MODE=${FIXTURE_MODE}
COPY journal /journal
# The folder its storage area is mounted at, owned by its user.
COPY --chown=65534:65534 files /data/db
USER 65534:65534
EXPOSE 8080
ENTRYPOINT ["/journal"]

# Deploy a Spring Boot app

**To deploy a Spring Boot app on Gregale, add a `Dockerfile` that builds the
jar, listen on `${PORT}`, and run `gregale deploy`.** Gregale builds the
image, runs your Flyway migrations against a PostgreSQL database it creates
for you, and serves the app over HTTPS. The JVM's start-up time matters less
here than on other platforms: Gregale snapshots the app after it starts, and a
parked app wakes from that snapshot. Ours took 3.3 seconds to start the first
time and 169 ms to wake.

```yaml
# gregale.yaml
access: public
hosting:
  health: /healthz
release:
  command: java -jar /app/notes-api.jar migrate
databases:
  - database: my-api-db
    env: DATABASE_URL
    access: read_write
    create:
      postgres_major: 17
  - database: my-api-db
    env: MIGRATION_DATABASE_URL
    access: migration
```

```bash
gregale deploy --name my-api
curl https://my-api.gregale.app/
```

Gregale builds Node, Python and Go from source, but not Java, which is why
Spring needs the `Dockerfile`. Quarkus, Micronaut and other JVM servers work
the same way. What every framework shares is on
[Deploy a web framework](frameworks.md).

## Prepare the app

Listen on every interface and the port in `PORT`. In
`application.properties`:

```properties
server.address=0.0.0.0
server.port=${PORT:8080}
server.shutdown=graceful
spring.lifecycle.timeout-per-shutdown-phase=20s

# Gregale terminates TLS; see "HTTPS links and visitor IPs".
server.forward-headers-strategy=native
server.tomcat.remoteip.host-header=
```

`server.shutdown=graceful` finishes open requests when an instance is
replaced. Hobby gives the app 30 seconds before it is killed, so 20 seconds
leaves time to close the connection pool.

Add a quick health endpoint that doesn't touch the database:

```java
@GetMapping("/healthz")
Map<String, Boolean> health() {
    return Map.of("ok", true);
}
```

Spring Boot Actuator's `/actuator/health` works too, but by default it checks
the database, so a stopped database fails the health check. Use
`/actuator/health/liveness` instead, with
`management.endpoint.health.probes.enabled=true`. With Spring Security on the
classpath, permit the path you choose.

## Dockerfile

Add a `Dockerfile` at the project root. This one builds with Maven, then
uses `jlink` to make a Java runtime with only the JDK modules Spring Boot
and the PostgreSQL driver need. Replace `notes-api` with your jar's name (the
`finalName` in `pom.xml`):

```dockerfile
FROM maven:3.9-eclipse-temurin-25 AS build
WORKDIR /src
COPY pom.xml .
RUN mvn -B -q dependency:go-offline
COPY src src
RUN mvn -B -q -DskipTests package
RUN jlink --add-modules java.base,java.desktop,java.instrument,java.logging,java.management,java.naming,java.net.http,java.security.jgss,java.sql,jdk.crypto.ec,jdk.unsupported,jdk.zipfs \
      --strip-debug --no-man-pages --no-header-files --compress=zip-6 --output /jre

FROM debian:bookworm-slim
COPY --from=build /jre /opt/java
COPY --from=build /src/target/notes-api.jar /app/notes-api.jar
ENV PATH="/opt/java/bin:$PATH"
ENV JAVA_TOOL_OPTIONS="-XX:MaxRAMPercentage=75 -XX:+UseSerialGC"
EXPOSE 8080
CMD ["java", "-jar", "/app/notes-api.jar"]
```

- **Keep the image small.** Every plan caps the app's filesystem (see
  [Plans and pricing](plans.md)). This image unpacked to 118 MB in our latest
  test. The full `eclipse-temurin` JRE image is much larger once unpacked and
  can fail the build with `app_layer_too_large`, even on the Scale plan.
- **JDK modules.** A library that needs a module the `jlink` line leaves out
  fails at start with `NoClassDefFoundError` for a `java.*` or `javax.*`
  class. Add the module, or list what your jar needs with
  `jdeps --ignore-missing-deps --print-module-deps`.
- With Gradle, build with `./gradlew bootJar` and copy
  `build/libs/*.jar` instead. The `plain` jar in the same folder does not
  start; copy the other one.
- Each build gets 2 vCPU, 2048 MB of memory and 15 minutes; see
  [Builds and framework detection](build.md).

## Who can call the API

On Hobby, Pro and Scale a new app is private, and its URL answers `401` until
you open it. `access: public` opens it from the first deploy. If the app is
already deployed without that line, run:

```bash
gregale app update my-api --no-require-authn
```

Two different `401` answers are easy to confuse. Gregale's comes before your
code runs, so nothing appears in the app's logs. Spring Security's comes from
your app and usually carries a `WWW-Authenticate` header. For your own logins
or JWTs, set `access: public` and let Spring Security check them.

## HTTPS links and visitor IPs

Gregale handles HTTPS and sends the app plain HTTP, with the original scheme
and the visitor's address in headers. Without the two properties above,
`request.getScheme()` is `http`, `getRemoteAddr()` is an internal address, and
Spring Security builds `http://` redirect URIs that OAuth providers reject.

`server.forward-headers-strategy=native` makes Tomcat read the headers. On a
deployed Spring Boot 4.1 app it gave `https`, `isSecure()` true and the
visitor's address.

The empty `server.tomcat.remoteip.host-header` keeps Tomcat from also taking
the host name from `X-Forwarded-Host`, which any client can send. We sent a
request with a made-up host: without the empty property the app built links
to that host, and with it the app kept its own. `Host` is already the name
the visitor used, so nothing is lost. The `framework` strategy has no such
switch, so prefer `native`.

## Add PostgreSQL

The `databases:` block creates the database on the first deploy, waits until
it is ready, and binds it twice: `DATABASE_URL` for the serving app, and
`MIGRATION_DATABASE_URL`, which can change the schema, for the release command
only.

Both arrive in the `postgresql://user:password@host:port/db` form. JDBC can't
read that form directly, so turn it into a JDBC URL and credentials when you
build the data source:

```java
@Bean
@ConfigurationProperties("spring.datasource.hikari")
HikariDataSource dataSource() {
    URI uri = URI.create(System.getenv("DATABASE_URL"));
    String[] user = uri.getRawUserInfo().split(":", 2);
    HikariDataSource ds = new HikariDataSource();
    ds.setDriverClassName("org.postgresql.Driver");
    ds.setJdbcUrl("jdbc:postgresql://" + uri.getHost() + ":" + uri.getPort()
            + uri.getRawPath() + (uri.getRawQuery() == null ? "" : "?" + uri.getRawQuery()));
    ds.setUsername(URLDecoder.decode(user[0], UTF_8));
    ds.setPassword(URLDecoder.decode(user[1], UTF_8));
    return ds;
}
```

```properties
# Start without waiting for the database, and keep each instance's pool small.
spring.datasource.hikari.initialization-fail-timeout=-1
spring.datasource.hikari.minimum-idle=0
spring.datasource.hikari.maximum-pool-size=5
```

`DATABASE_URL` goes through a connection pooler in transaction mode. The
PostgreSQL JDBC driver's prepared statements work through it. With
`minimum-idle=0` the pool closes unused connections, so an idle database can
suspend.

With Spring Data JPA, set `spring.jpa.hibernate.ddl-auto=validate`. `update`
fails, because the serving credential can't change the schema.

For an app that is already deployed,
`gregale add postgres --app my-api --with-migrations` creates the same two
bindings. Managed PostgreSQL needs the Hobby plan or higher. See
[Managed PostgreSQL](postgres.md#connect-an-app).

## Run Flyway as a release command

Don't let Flyway or Liquibase migrate when the server starts. Turn it off
(`spring.flyway.enabled=false`), and have the jar migrate and exit when it's
started with a `migrate` argument:

```java
public static void main(String[] args) {
    if (args.length > 0 && args[0].equals("migrate")) {
        // Build the JDBC URL from MIGRATION_DATABASE_URL as above.
        Flyway.configure()
                .dataSource(jdbcUrl, user, password)
                .locations("classpath:db/migration")
                .load()
                .migrate();
        return;
    }
    SpringApplication.run(NotesApplication.class, args);
}
```

The release command runs before the new version takes traffic; if it fails,
the previous version keeps serving. Flyway holds a session lock while it
migrates, which the direct migration connection supports.

Pointing Flyway at a database that already has tables stops with
`Found non-empty schema(s) "public" but no schema history table`. Add
`.baselineOnMigrate(true).baselineVersion("0")` before `.load()` for the first
run. We hit this in our own test, and it fixed it.
[Flyway does not run](https://gregale.dev/articles/spring-boot-flyway-not-running)
covers the other causes.

## Memory

`-XX:MaxRAMPercentage=75` sizes the heap from the instance's memory, not the
host's, and leaves the rest for threads and class data. A small Spring Boot API
runs in 512 MB. For a larger one, use Pro or Scale and raise it with
`gregale app update my-api --ram 1024`. If the app disappears from the logs with
no Java error, it ran out of memory outside the heap; see
[Spring Boot memory in Docker](https://gregale.dev/articles/spring-boot-docker-memory).

## Configuration, secrets and files

```bash
gregale env set --app my-api APP_JWT_SECRET="$(openssl rand -base64 32)"
```

Spring maps environment variables to properties, so `APP_JWT_SECRET` sets
`app.jwt-secret`. Set `SPRING_PROFILES_ACTIVE=prod` the same way. To set
values before the first deploy, reserve the app with
`gregale deploy --create-only --name my-api`. See [Secrets](secrets.md).

The filesystem is ephemeral, and each instance has its own. Keep uploads in
[object storage](object-storage.md), which works with the AWS SDK for Java.

## Scheduled work

`@Scheduled` methods stop while the app is parked. Let a [cron](crons.md) call
an endpoint instead; the request wakes the app:

```yaml
triggers:
  - kind: cron
    app: my-api
    schedule: "0 3 * * *"
    path: /jobs/nightly
```

```java
@PostMapping("/jobs/nightly")
void nightly(@RequestHeader(name = "X-Faas-Invocation-Source", required = false) String source) {
    if (!"cron".equals(source)) {
        throw new ResponseStatusException(HttpStatus.NOT_FOUND);
    }
    reports.sendNightly();
}
```

Gregale removes that header from visitors' requests, so only your cron can
pass the check. The endpoint has 30 seconds to answer. With Spring Security,
permit the path and exempt it from CSRF.

## Deploy and check

```bash
gregale deploy --dry-run
gregale deploy --name my-api
curl -i https://my-api.gregale.app/
```

Check one of your own endpoints with `curl`, not `/healthz`, which Gregale can
answer at the edge without your app. To deploy on every push, see
[Deploy from GitHub](deploys.md#deploy-from-github).

## Use your own domain

```bash
gregale domain create --app my-api --domain api.example.com
gregale domain verify api.example.com --wait --timeout 10m
```

The first command prints what to add at your DNS provider, and the second
waits until the domain works over HTTPS. See [Domains](domains.md).

## What it costs

You pay for memory while an instance runs, and nothing while the app is
parked, which matters more for a JVM than for a small Go service. Hobby costs
$10 a month and includes 200 GB-RAM-hours, about 394 hours of a 512 MB
instance, and one PostgreSQL database with 1 GiB of storage. Usage past that is
$0.05 per GB-RAM-hour, up to your [spend cap](billing.md#spend-cap). See
[Plans and pricing](plans.md) and
[Where to host Spring Boot](https://gregale.dev/articles/where-to-host-spring-boot).

## Common errors

Start with these two commands:

```bash
gregale app health my-api --errors
gregale logs my-api
```

| What you see | Cause and fix |
| --- | --- |
| `401` on every endpoint, nothing in the logs | The app is private. Add `access: public` to `gregale.yaml`. |
| "No process listening on $PORT" (app_not_listening) | `server.port` is fixed. Use `${PORT:8080}`. |
| `no main manifest attribute` | The image holds the `plain` jar. Copy the executable one. |
| `NoClassDefFoundError` for a `java.*` class | A module is missing from the `jlink` line. |
| "App too large" (app_layer_too_large) | The image carries a full JRE or JDK. Use the `jlink` stage. |
| `permission denied for schema public` | Flyway or Hibernate changes the schema at startup. Move it to the release command. |
| `Found non-empty schema(s) "public"` | The database had tables before Flyway. Baseline it once. |
| OAuth login fails with a redirect mismatch | `server.forward-headers-strategy` is not set. |

## Example repository

[gregale-dev/spring-boot-postgres](https://github.com/gregale-dev/spring-boot-postgres)
is the app on this page: a Spring Boot JSON API with `JdbcClient`, Flyway
migrations as the release command, the `DATABASE_URL` parsing above, and the
`jlink` Dockerfile. Its `gregale.yaml` creates the database, so one command
deploys both:

```bash
git clone https://github.com/gregale-dev/spring-boot-postgres
cd spring-boot-postgres
gregale deploy --name my-spring-api
```

On December 25, 2026, a deploy took 70 seconds with the database already there.
On November 29, a parked copy at 512 MB was restored from its snapshot in
111 ms and was running 169 ms after the request arrived.

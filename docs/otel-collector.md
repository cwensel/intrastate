# Shipping the usage log to an OpenTelemetry collector

intrastate writes no telemetry of its own and links no OpenTelemetry
SDK. Its one record is the opt-in usage log, which writes one JSON line
per `flow resolve`, `flow set-state`, `flow init-state` and `lint`. To
watch that record live in Loki, Tempo or any other OTLP backend, run an
OpenTelemetry Collector beside it. The collector tails the file,
parses each line into a log record, removes the tag values, and exports
over OTLP. This page is that collector's configuration.

## Turn the log on

```sh
export INTRASTATE_USAGE_LOG=/var/log/intrastate/usage.ndjson
export INTRASTATE_USAGE_CALLER=my-run-42     # optional: copied into `caller`
```

`INTRASTATE_USAGE_LOG` is the only switch. The log is off when the
variable is unset or one of `0`, `false`, `off` or `no`. An absolute
path turns it on. Any other value leaves it off and prints a warning.
`intrastate --help-all` (Usage log) is the live reference. The field
list and its append-only rule are in the package doc of
`internal/cli/usagelog`. This page does not copy them.

Four facts about the file shape the collector setup:

- It is created `0600` and is never rotated. Its directory is not
  created. Run the collector as the user that runs intrastate, or it
  cannot read the file.
- `ts` is RFC 3339 with an offset, at second precision.
- `code` (the refusal or failure code) is absent on success.
- `tags` is an object of `--tag` key to supplied value. It is absent
  on `lint` lines and on some early refusals, such as a `--tag` value
  outside its declared domain.

## The sink rule

- **The local file keeps tag values.** It holds the caller's own
  values, so it is created `0600`.
- **The network export carries tag keys and codes only.** The
  collector blanks every value in `tags` and replaces the record body
  (the raw line, which repeats them) with the verb before export.

There is no second toggle. Everything else in a line is exported as an
attribute: `verb`, `exit`, `code`, `rule`, `dispositions`, `elapsed_ms`,
the finding counts, and the rest of the line. `outcome`, `caller` and
`model` are also caller-supplied. They are exported by default. To keep
any of them off the network, add the optional `delete_key` lines below.

## Collector configuration

```yaml
extensions:
  file_storage:
    directory: /var/lib/otelcol/intrastate   # read offsets survive a restart

receivers:
  file_log/intrastate:
    include:
      - ${env:INTRASTATE_USAGE_LOG}
    start_at: beginning
    storage: file_storage
    operators:
      - type: json_parser
        timestamp:
          parse_from: attributes.ts
          layout_type: gotime
          layout: "2006-01-02T15:04:05Z07:00"

processors:
  transform/intrastate:
    error_mode: propagate
    log_statements:
      - context: log
        statements:
          # Tag keys stay, values go. The guard is required: lines with
          # no `tags` would otherwise fail the statement and drop the batch.
          - replace_all_patterns(log.attributes["tags"], "value", ".*", "") where log.attributes["tags"] != nil
          # The body is the raw line, tag values included.
          - set(log.body, log.attributes["verb"])
          - delete_key(log.attributes, "ts")
          # Optional: keep these caller-supplied fields local too.
          # - delete_key(log.attributes, "caller")
          # - delete_key(log.attributes, "model")
          # - delete_key(log.attributes, "outcome")
  batch: {}

exporters:
  otlp_http:
    endpoint: ${env:OTEL_EXPORTER_OTLP_ENDPOINT}

service:
  extensions: [file_storage]
  pipelines:
    logs/intrastate:
      receivers: [file_log/intrastate]
      processors: [transform/intrastate, batch]
      exporters: [otlp_http]
```

Notes:

- `ts` becomes the record's timestamp. The collector's read time is
  the observed timestamp.
- Numbers (`exit`, `elapsed_ms`) arrive as doubles. No severity is set.
  To set one, use an OTTL `set(log.severity_number, …)` statement, not
  the receiver's severity parser, which does not map these numbers.
- The refusal `code` is the natural metric dimension. To count records
  by code, add a `count` connector.
- `OTEL_EXPORTER_OTLP_ENDPOINT` is substituted into the collector's
  exporter as a base URL (`/v1/logs` is appended). intrastate reads no
  `OTEL_*` variable. Headers and TLS go in the exporter's own `headers`
  and `tls` keys.
- Collector 0.166.0 names these components `file_log` and `otlp_http`,
  and warns on the older `filelog` and `otlphttp` aliases.

## Run it

Use the contrib image, which includes `file_log`, `transform` and
`file_storage`. Mount the log's directory read-only, and run as your
own user so the collector can read the `0600` file:

```sh
log_dir=$(dirname "$INTRASTATE_USAGE_LOG")
mkdir -p "$HOME/.local/state/otelcol-intrastate"
docker run -d --name otelcol-intrastate \
  --user "$(id -u):$(id -g)" \
  -v "$log_dir:/var/log/intrastate:ro" \
  -v "$HOME/.local/state/otelcol-intrastate:/var/lib/otelcol/intrastate" \
  -v "$PWD/otel-collector.yaml:/etc/otelcol-contrib/config.yaml:ro" \
  -e INTRASTATE_USAGE_LOG="/var/log/intrastate/$(basename "$INTRASTATE_USAGE_LOG")" \
  -e OTEL_EXPORTER_OTLP_ENDPOINT=http://collector.example:4318 \
  otel/opentelemetry-collector-contrib:0.166.0
```

Inside the container, `INTRASTATE_USAGE_LOG` is the path where the file
is mounted. The collector reads the variable only to find the file.

To check the output before pointing it at a backend, define a `debug`
exporter (`verbosity: detailed`) and use it in place of `otlp_http`.
Expect one record per line. The body should be the verb, `code` should
be present on refusals, and `tags` should hold keys with empty values.

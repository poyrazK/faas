// Managed Node request tracing bootstrap (ADR-958). Failures affect
// diagnostics only and never prevent the application from starting.
'use strict';
function resolvable(specifier) {
  try { return require.resolve(specifier) !== ''; } catch (_) { return false; }
}
// A function worker gets its requests over stdin, so the HTTP instrumentation
// sees no inbound request: every span the handler makes would start a trace of
// its own. The function adapter (pkg/fnadapter) runs each request through this
// hook, which opens the server span under the request's traceparent.
function installFunctionRequestSpans(api) {
  if (!api) return;
  const { context, propagation, trace, SpanKind, SpanStatusCode } = api;
  const tracer = trace.getTracer('gregale.function');
  globalThis[Symbol.for('gregale.tracing.functionRequest.v1')] = (request, run) => {
    const carrier = {};
    for (const [name, value] of Object.entries(request.headers || {})) carrier[name.toLowerCase()] = value;
    const method = request.method || 'POST';
    const span = tracer.startSpan(method, {
      kind: SpanKind.SERVER,
      attributes: { 'http.request.method': method, 'url.path': request.path || '/' },
    }, propagation.extract(context.active(), carrier));
    const failed = (error) => {
      span.recordException(error);
      span.setStatus({ code: SpanStatusCode.ERROR });
      span.end();
      throw error;
    };
    let result;
    try {
      result = context.with(trace.setSpan(context.active(), span), run);
    } catch (error) { return failed(error); }
    return Promise.resolve(result).then((value) => { span.end(); return value; }, failed);
  };
}
// make tracing-bundle defines GREGALE_TRACING_BUNDLED: the single-file build
// guest-init carries has the packages inlined, so there is nothing to resolve.
const bundled = typeof GREGALE_TRACING_BUNDLED !== 'undefined';
if (process.env.FAAS_TRACING_ENABLED === '1' && (bundled || resolvable('@opentelemetry/sdk-node'))) {
  try {
    // NodeSDK.start() installs both the CommonJS require hook and the ESM
    // loader hook, so CommonJS and ESM applications are covered.
    const { NodeSDK } = require('@opentelemetry/sdk-node');
    const { getNodeAutoInstrumentations } = require('@opentelemetry/auto-instrumentations-node');
    const { OTLPTraceExporter } = require('@opentelemetry/exporter-trace-otlp-proto');
    const config = {
      // The exporter reads OTEL_EXPORTER_OTLP_TRACES_ENDPOINT, which
      // guest-init points at the local bridge.
      traceExporter: new OTLPTraceExporter(),
      instrumentations: [getNodeAutoInstrumentations({
        // Filesystem, DNS and socket spans are high volume and say little
        // about request latency regressions.
        '@opentelemetry/instrumentation-fs': { enabled: false },
        '@opentelemetry/instrumentation-dns': { enabled: false },
        '@opentelemetry/instrumentation-net': { enabled: false },
      })],
    };
    // ADR-213 runtime adapter: no logRecordProcessors here, so NodeSDK builds
    // its logger provider from OTEL_LOGS_EXPORTER, which guest-init points at
    // the bridge's /v1/logs unless the app configured its own. The pino and
    // bunyan instrumentations then send each record with the active trace
    // context.
    const sdk = new NodeSDK(config);
    sdk.start();
    // Flush on a natural exit only. A SIGTERM listener would replace Node's
    // default terminate-on-SIGTERM and stall the guest's graceful stop.
    process.once('beforeExit', () => { sdk.shutdown().catch(() => {}); });
    installFunctionRequestSpans(require('@opentelemetry/sdk-node').api);
  } catch (_) { /* diagnostics never prevent the application from serving */ }
}

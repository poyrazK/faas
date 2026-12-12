/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppLogDrainAnalyticsResponse } from '../models/AppLogDrainAnalyticsResponse.js';
import type { AppLogDrainHealthResponse } from '../models/AppLogDrainHealthResponse.js';
import type { AppLogDrainResponse } from '../models/AppLogDrainResponse.js';
import type { CreateAppLogDrainRequest } from '../models/CreateAppLogDrainRequest.js';
import type { Dashboard } from '../models/Dashboard.js';
import type { DashboardData } from '../models/DashboardData.js';
import type { DashboardRequest } from '../models/DashboardRequest.js';
import type { DashboardsResponse } from '../models/DashboardsResponse.js';
import type { IncidentDetail } from '../models/IncidentDetail.js';
import type { IncidentNote } from '../models/IncidentNote.js';
import type { IncidentNoteRequest } from '../models/IncidentNoteRequest.js';
import type { IncidentsResponse } from '../models/IncidentsResponse.js';
import type { LogEventFacetsResponse } from '../models/LogEventFacetsResponse.js';
import type { LogEventsResponse } from '../models/LogEventsResponse.js';
import type { LogSavedSearch } from '../models/LogSavedSearch.js';
import type { LogSavedSearchesResponse } from '../models/LogSavedSearchesResponse.js';
import type { LogSavedSearchRequest } from '../models/LogSavedSearchRequest.js';
import type { Problem } from '../models/Problem.js';
import type { ServiceMapResponse } from '../models/ServiceMapResponse.js';
import type { SidecarTimelineResponse } from '../models/SidecarTimelineResponse.js';
import type { Trace } from '../models/Trace.js';
import type { UpdateAppLogDrainRequest } from '../models/UpdateAppLogDrainRequest.js';
import type { WakeTimelineResponse } from '../models/WakeTimelineResponse.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class ObservabilityService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Search an app's log events.
   * Internal preview, enabled by
   * `FAAS_LOG_SEARCH_ENABLED=1`; otherwise 403 `log_search_unavailable`.
   * Requires apps:read or admin.
   *
   * Returns one newest-first page of the app's log ledger. Filters
   * combine with AND. A text search (`q`) covers at most 24 hours and
   * answers 400 `log_search_window_too_large` beyond that; every search
   * runs under a 5 second statement timeout and answers 503
   * `log_search_timeout` when it trips. An account runs at most 2 log
   * reads at once; a read that waits over 2 seconds for one answers 429
   * `log_reads_busy` with Retry-After. Pass `next_cursor` back as
   * `cursor` for the following page.
   *
   * @returns LogEventsResponse One page of matching events.
   * @returns Problem Invalid filters, a window over its bound, a timeout, or the preview is disabled.
   * @throws ApiError
   */
  public static searchAppLogEvents({
    slug,
    since,
    until,
    source,
    level,
    route,
    status,
    deploymentId,
    requestId,
    traceId,
    q,
    saved,
    limit = 100,
    cursor,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Window start, as a lookback duration (15m, 6h, 3d) or RFC 3339. Defaults to one hour before until and is clamped to the plan's log retention.
     */
    since?: string,
    /**
     * Exclusive window end (RFC 3339). Defaults to and is clamped to now.
     */
    until?: string,
    /**
     * Keep one ledger source.
     */
    source?: 'runtime' | 'build' | 'deploy' | 'http' | 'network' | 'dns',
    /**
     * Comma list of severities to keep (trace, debug, info, warn, error, fatal).
     */
    level?: string,
    /**
     * Exact route template without the method, such as /checkout/{id}.
     */
    route?: string,
    /**
     * Exact HTTP status (502) or a status class (5xx).
     */
    status?: string,
    /**
     * Keep events from one deployment.
     */
    deploymentId?: string,
    /**
     * Keep events whose request id or trace id equals this value.
     */
    requestId?: string,
    /**
     * Keep events carrying this W3C trace id.
     */
    traceId?: string,
    /**
     * Case-insensitive literal substring of the message, 2 to 256 characters. Text searches cover at most 24 hours.
     */
    q?: string,
    /**
     * Name of one of the app's saved log searches. Its filters apply unless the request sets the same parameter.
     */
    saved?: string,
    /**
     * Page size.
     */
    limit?: number,
    /**
     * The next_cursor of the previous page.
     */
    cursor?: string,
  }): CancelablePromise<LogEventsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/log-events',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'source': source,
        'level': level,
        'route': route,
        'status': status,
        'deployment_id': deploymentId,
        'request_id': requestId,
        'trace_id': traceId,
        'q': q,
        'saved': saved,
        'limit': limit,
        'cursor': cursor,
      },
    });
  }
  /**
   * Count an app's log events by facet.
   * Internal preview behind `FAAS_LOG_SEARCH_ENABLED=1`.
   * Takes the same filters as the search and counts the matches by
   * source, level, status class, and the ten busiest routes. Counts sum
   * each event's occurrences. The window is at most 7 days.
   *
   * @returns LogEventFacetsResponse Facet counts for the window.
   * @returns Problem Invalid filters, a window over 7 days, a timeout, or the preview is disabled.
   * @throws ApiError
   */
  public static getAppLogEventFacets({
    slug,
    since,
    until,
    source,
    level,
    route,
    status,
    deploymentId,
    requestId,
    traceId,
    q,
    saved,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Window start, as a lookback duration (15m, 6h, 3d) or RFC 3339. Defaults to one hour before until and is clamped to the plan's log retention.
     */
    since?: string,
    /**
     * Exclusive window end (RFC 3339). Defaults to and is clamped to now.
     */
    until?: string,
    /**
     * Keep one ledger source.
     */
    source?: 'runtime' | 'build' | 'deploy' | 'http' | 'network' | 'dns',
    /**
     * Comma list of severities to keep (trace, debug, info, warn, error, fatal).
     */
    level?: string,
    /**
     * Exact route template without the method, such as /checkout/{id}.
     */
    route?: string,
    /**
     * Exact HTTP status (502) or a status class (5xx).
     */
    status?: string,
    /**
     * Keep events from one deployment.
     */
    deploymentId?: string,
    /**
     * Keep events whose request id or trace id equals this value.
     */
    requestId?: string,
    /**
     * Keep events carrying this W3C trace id.
     */
    traceId?: string,
    /**
     * Case-insensitive literal substring of the message, 2 to 256 characters. Text searches cover at most 24 hours.
     */
    q?: string,
    /**
     * Name of one of the app's saved log searches. Its filters apply unless the request sets the same parameter.
     */
    saved?: string,
  }): CancelablePromise<LogEventFacetsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/log-events/facets',
      path: {
        'slug': slug,
      },
      query: {
        'since': since,
        'until': until,
        'source': source,
        'level': level,
        'route': route,
        'status': status,
        'deployment_id': deploymentId,
        'request_id': requestId,
        'trace_id': traceId,
        'q': q,
        'saved': saved,
      },
    });
  }
  /**
   * List the account's custom dashboards.
   * Internal preview behind `FAAS_CUSTOM_DASHBOARDS_ENABLED=1`.
   * Returns the account's saved dashboards by name.
   *
   * @returns DashboardsResponse The account's dashboards.
   * @returns Problem The preview is disabled.
   * @throws ApiError
   */
  public static listDashboards(): CancelablePromise<DashboardsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/dashboards',
    });
  }
  /**
   * Create a custom dashboard.
   * Saves a named dashboard of up to 24 widgets. Each widget references a
   * signal by kind (app_metric, log_count, custom_metric, slo) and an app
   * the account owns. An account keeps at most 20 dashboards.
   *
   * @returns Problem Invalid widgets, a taken name (dashboard_name_taken), the per-account limit (dashboard_quota_exceeded), or the preview is disabled.
   * @returns Dashboard The created dashboard, with widget defaults applied.
   * @throws ApiError
   */
  public static createDashboard({
    requestBody,
  }: {
    requestBody: DashboardRequest,
  }): CancelablePromise<Problem | Dashboard> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/dashboards',
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Get a custom dashboard.
   * Returns one of the account's dashboards with its widgets.
   * @returns Dashboard The dashboard.
   * @returns Problem No such dashboard (dashboard_not_found), or the preview is disabled.
   * @throws ApiError
   */
  public static getDashboard({
    id,
  }: {
    /**
     * Dashboard id.
     */
    id: string,
  }): CancelablePromise<Dashboard | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/dashboards/{id}',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Replace a custom dashboard.
   * Replaces the dashboard's name and widgets.
   * @returns Dashboard The replaced dashboard.
   * @returns Problem Invalid widgets, a taken name, no such dashboard, or the preview is disabled.
   * @throws ApiError
   */
  public static replaceDashboard({
    id,
    requestBody,
  }: {
    /**
     * Dashboard id.
     */
    id: string,
    requestBody: DashboardRequest,
  }): CancelablePromise<Dashboard | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/dashboards/{id}',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Delete a custom dashboard.
   * Deletes one of the account's dashboards.
   * @returns Problem No dashboard to delete (dashboard_not_found), or the preview is disabled.
   * @throws ApiError
   */
  public static deleteDashboard({
    id,
  }: {
    /**
     * Dashboard id.
     */
    id: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/dashboards/{id}',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Read a custom dashboard's widgets.
   * Resolves every widget for its window through the code behind the
   * per-app endpoints: request metrics, log search counts, pushed custom
   * metrics and SLO status. A widget that cannot be read carries `error`
   * and no value; the rest still resolve. An account reads at most two
   * dashboards at once; a third read is refused with 429
   * `dashboard_data_busy` and `Retry-After`.
   *
   * @returns DashboardData The resolved widgets.
   * @returns Problem No dashboard to read widgets for (dashboard_not_found), two reads of the account's dashboards already in progress (dashboard_data_busy), or the preview is disabled.
   * @throws ApiError
   */
  public static getDashboardData({
    id,
  }: {
    /**
     * Dashboard id.
     */
    id: string,
  }): CancelablePromise<DashboardData | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/dashboards/{id}/data',
      path: {
        'id': id,
      },
    });
  }
  /**
   * List the account's incidents.
   * Internal preview behind `FAAS_INCIDENTS_ENABLED=1`.
   * One list of alert rule firing periods, route monitor incidents and
   * platform incidents from the status page: everything open plus what
   * resolved since `since`, open first, then newest first, at most 100.
   * Each entry says who in the account acknowledged it. A source that
   * cannot be read (including `acknowledgements`) is named in
   * `unavailable_sources`.
   *
   * @returns IncidentsResponse The incidents.
   * @returns Problem An invalid query, an unknown app, or the preview is disabled.
   * @throws ApiError
   */
  public static listIncidents({
    app,
    status,
    since,
  }: {
    /**
     * Keep one app's incidents (platform incidents always show).
     */
    app?: string,
    /**
     * `open` lists open incidents only; `all` (the default) adds resolved ones.
     */
    status?: 'open' | 'all',
    /**
     * RFC 3339; resolved incidents from here on. Default 7 days ago, at most 30.
     */
    since?: string,
  }): CancelablePromise<IncidentsResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/incidents',
      query: {
        'app': app,
        'status': status,
        'since': since,
      },
    });
  }
  /**
   * Read an incident and its evidence.
   * The incident with what the platform has for it: an alert's
   * notifications and the log context its newest one carried, a platform
   * incident's status updates, for an app incident the app's change
   * timeline from an hour before it opened until it resolved, and the
   * account's acknowledgement and notes.
   * For a `regression-` incident ID from a route regression webhook,
   * returns the recorded 5xx comparison and availability of the exact request
   * sample, plus any registered draft repair. This lookup uses the app's
   * debugger access and plan.
   *
   * @returns IncidentDetail The incident.
   * @returns Problem No such incident (incident_not_found), or the relevant feature is unavailable.
   * @throws ApiError
   */
  public static getIncident({
    id,
  }: {
    /**
     * Incident ID, prefixed with its source (`alert-`, `route-`, `platform-`, or `regression-` for read-only lookup).
     */
    id: string,
  }): CancelablePromise<IncidentDetail | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/incidents/{id}',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Acknowledge an open incident.
   * Records that someone in the account took the incident on. An
   * account acknowledges an incident once; acknowledging again returns
   * the first acknowledgement with 200. Acknowledging does not change
   * what an alert rule sends.
   *
   * @returns IncidentNote The account's existing acknowledgement.
   * @returns Problem No such incident (incident_not_found), a resolved incident (incident_resolved), the per-incident note limit (incident_notes_limit), or the preview is disabled.
   * @throws ApiError
   */
  public static acknowledgeIncident({
    id,
  }: {
    /**
     * Incident ID, prefixed with its source (`alert-`, `route-`, `platform-`, or `regression-` for read-only lookup).
     */
    id: string,
  }): CancelablePromise<IncidentNote | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/incidents/{id}/acknowledge',
      path: {
        'id': id,
      },
    });
  }
  /**
   * Add a note to an incident.
   * Appends a note to an open or resolved incident. Notes cannot be
   * edited or deleted. A note is at most 2000 characters, and an
   * incident holds at most 100 notes from an account, its
   * acknowledgement included.
   *
   * @returns Problem An empty or too long note, no such incident (incident_not_found), the per-incident note limit (incident_notes_limit), or the preview is disabled.
   * @returns IncidentNote The note.
   * @throws ApiError
   */
  public static addIncidentNote({
    id,
    requestBody,
  }: {
    /**
     * Incident ID, prefixed with its source (`alert-`, `route-`, `platform-`, or `regression-` for read-only lookup).
     */
    id: string,
    requestBody: IncidentNoteRequest,
  }): CancelablePromise<Problem | IncidentNote> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/incidents/{id}/notes',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * List an app's saved log searches.
   * Internal preview behind `FAAS_LOG_SEARCH_ENABLED=1`.
   * Returns the app's saved searches by name. Each holds filters only;
   * a search, the dashboard or an alert brings its own window.
   *
   * @returns LogSavedSearchesResponse The app's saved searches.
   * @returns Problem Unknown app, or the preview is disabled.
   * @throws ApiError
   */
  public static listAppLogSavedSearches({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<LogSavedSearchesResponse | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/log-searches',
      path: {
        'slug': slug,
      },
    });
  }
  /**
   * Create a saved log search or replace its filters.
   * Stores the query canonically: only source, level, status, route,
   * deployment_id, request_id, trace_id and q, one value each. An app
   * keeps at most 25 saved searches; replacing one never counts.
   *
   * @returns LogSavedSearch The stored saved search.
   * @returns Problem Invalid name or filters, the per-app limit (log_saved_search_quota_exceeded), or the preview is disabled.
   * @throws ApiError
   */
  public static putAppLogSavedSearch({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved log search name, 1 to 63 lowercase letters, digits and dashes.
     */
    name: string,
    requestBody: LogSavedSearchRequest,
  }): CancelablePromise<LogSavedSearch | Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/log-searches/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
    });
  }
  /**
   * Delete a saved log search.
   * Deletes the app's saved search by name.
   * @returns Problem No such saved search (log_saved_search_not_found), or the preview is disabled.
   * @throws ApiError
   */
  public static deleteAppLogSavedSearch({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Saved log search name, 1 to 63 lowercase letters, digits and dashes.
     */
    name: string,
  }): CancelablePromise<Problem> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/log-searches/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
    });
  }
  /**
   * List runtime log destinations for this app.
   * @returns AppLogDrainResponse The configured log destinations. Authentication headers are always masked.
   * @throws ApiError
   */
  public static listAppLogDrains({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<Array<AppLogDrainResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/log-drains',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_log_drains_not_allowed — the plan does not include customer runtime log destinations.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Export runtime logs to an external HTTP or OTLP endpoint.
   * The platform tails the existing per-instance runtime log ring and
   * forwards each line through a bounded queue. `http_json` sends a
   * provider-neutral JSON record; `otlp` sends an OTLP/HTTP JSON logs
   * envelope suitable for a collector or vendor OTLP endpoint. The URL
   * is SSRF-checked, and auth_header is sealed at rest and never echoed.
   *
   * @returns AppLogDrainResponse Log drain created.
   * @throws ApiError
   */
  public static createAppLogDrain({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateAppLogDrainRequest,
  }): CancelablePromise<AppLogDrainResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/log-drains',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: app_log_drain_invalid — malformed log-drain kind, URL, or auth header.`,
        401: `code: unauthorized`,
        402: `code: plan_log_drains_not_allowed — the plan does not include customer runtime log destinations.`,
        403: `code: plan_log_drain_quota — per-app or per-account runtime log destination limit reached.`,
        404: `code: not_found`,
        409: `code: app_log_drain_invalid — malformed log-drain kind, URL, or auth header.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Fetch one runtime log destination.
   * @returns AppLogDrainResponse The log destination. Authentication headers are masked.
   * @throws ApiError
   */
  public static getAppLogDrain({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<AppLogDrainResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/log-drains/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_log_drains_not_allowed — the plan does not include customer runtime log destinations.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Update a runtime log destination.
   * @returns AppLogDrainResponse The updated log destination.
   * @throws ApiError
   */
  public static updateAppLogDrain({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody: UpdateAppLogDrainRequest,
  }): CancelablePromise<AppLogDrainResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/apps/{slug}/log-drains/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: app_log_drain_invalid — malformed log-drain kind, URL, or auth header.`,
        401: `code: unauthorized`,
        402: `code: plan_log_drains_not_allowed — the plan does not include customer runtime log destinations.`,
        404: `code: not_found`,
        409: `code: app_log_drain_invalid — malformed log-drain kind, URL, or auth header.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Delete a runtime log destination.
   * @returns void
   * @throws ApiError
   */
  public static deleteAppLogDrain({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/log-drains/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_log_drains_not_allowed — the plan does not include customer runtime log destinations.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Fetch durable delivery health for a runtime log destination.
   * Returns a customer-safe delivery snapshot. Authentication headers and
   * raw transport errors are never returned. Empty timestamps mean that
   * the corresponding event has not happened yet.
   *
   * @returns AppLogDrainHealthResponse Durable log-drain delivery health.
   * @throws ApiError
   */
  public static getAppLogDrainHealth({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<AppLogDrainHealthResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/log-drains/{id}/health',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_log_drains_not_allowed — the plan does not include customer runtime log destinations.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Fetch hourly delivery analytics for a runtime log destination.
   * Returns bounded, customer-safe hourly delivery history. The default
   * window is 24 hours; supported windows are 1h, 24h, 7d, and 30d.
   * Success rate is delivered records divided by delivered, failed, and
   * dropped terminal outcomes. Average latency includes queue wait and
   * endpoint time. The platform retains at least 30 days of samples.
   *
   * @returns AppLogDrainAnalyticsResponse Hourly customer-safe log-drain delivery analytics.
   * @throws ApiError
   */
  public static getAppLogDrainAnalytics({
    slug,
    id,
    window = '24h',
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    /**
     * History window. Defaults to 24h.
     */
    window?: '1h' | '24h' | '7d' | '30d',
  }): CancelablePromise<AppLogDrainAnalyticsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/log-drains/{id}/analytics',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'window': window,
      },
      errors: {
        400: `code: app_log_drain_invalid — malformed log-drain kind, URL, or auth header.`,
        401: `code: unauthorized`,
        402: `code: plan_log_drains_not_allowed — the plan does not include customer runtime log destinations.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Account service map of caller → target app edges.
   * Internal preview, enabled by `FAAS_SERVICE_MAP_ENABLED=1`;
   * otherwise 403 `service_map_unavailable`.
   *
   * Built from the unsampled service-proxy edge series. Both the
   * caller and the target are constrained to the account's apps.
   * Edges are ranked by call volume and capped at 500
   * (`truncated: true`). Latency percentiles cover successful calls
   * only. Prometheus failure returns 200 with null `nodes`/`edges`
   * and `source: "degraded: <reason>"`, as `/v1/apps/metrics` does.
   *
   * @returns ServiceMapResponse The service map.
   * @throws ApiError
   */
  public static getServiceMap({
    range = '1h',
  }: {
    /**
     * Observation window. Default `1h`.
     */
    range?: '5m' | '15m' | '1h' | '6h' | '24h' | '7d' | '15d',
  }): CancelablePromise<ServiceMapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/service-map',
      query: {
        'range': range,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_per_app_metrics_not_allowed — the account plan does not include per-app metrics or wake narratives; upgrade to Hobby or above.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the canonical wake-timeline frames for one wake.
   * Oldest-first (forward narrative). Returns every typed
   * `wake.*` events row for the given wake_id: queue_accepted
   * → admitted → boot_started → boot_completed →
   * readiness_200 → proxy_first_byte. Build and deploy
   * failures (`wake.build_failed`, `wake.deploy_failed`,
   * `wake.boot_failed`) are joined in alongside the success
   * path so a single GET shows the whole lifecycle.
   *
   * When an attempted restore falls back to a successful cold boot
   * because the application's `after_restore` callback failed, the
   * `wake.boot_completed` payload includes
   * `data.restore_fallback_reason: after_restore_failed`. The field is
   * absent on other wakes. This reason never contains callback URLs,
   * response bodies, or raw error text.
   *
   * For `wake.proxy_first_byte`, `data.latency_ms` is measured from
   * request/queue acceptance through the first upstream byte. New rows
   * also include `data.proxy_latency_ms` for the final bridge hop. Rows
   * written before this contract correction contain the former
   * proxy-only value in `latency_ms` and omit `proxy_latency_ms`.
   * Gateway rows may also include `data.gateway_phases_ms`, a per-wake
   * map of integer-millisecond durations for `pre_admission`,
   * `scheduler_wake`, `target_publication`, `post_publication`, and
   * `internal_proxy`. This keeps phase attribution joinable to one
   * `wake_id` without adding wake IDs as metric labels.
   *
   * The endpoint is a sub-resource of `/v1/apps/{slug}`;
   * auth and rate-limit share the per-app budget with
   * logs/metrics/wake. Cross-account access 404s the
   * same way unknown slugs do (forge-proof: every row's
   * `data.app_id` is verified to match the resolved app).
   * Wake narratives are a Hobby+ observability surface; Free
   * accounts receive 402 before slug or wake lookup.
   *
   * @returns WakeTimelineResponse Wake-timeline frames.
   * @throws ApiError
   */
  public static listWakeTimeline({
    slug,
    wakeId,
    since,
    limit = 200,
    pagination,
    cursor,
  }: {
    /**
     * App slug (lowercase, kebab-case; per-account unique).
     */
    slug: string,
    /**
     * The per-wake correlation handle minted by the scheduler
     * engine (UUID v4 in production). The endpoint returns
     * every `wake.*` events row whose `data.wake_id`
     * matches — the partial index `events_wake_id_idx` serves the read in O(frames)
     * regardless of the events table size.
     *
     */
    wakeId: string,
    /**
     * Exclusive at > since lower bound (RFC3339). Omission reads from retained history. keyset_v1 normalizes to UTC/PostgreSQL microseconds.
     */
    since?: string,
    /**
     * Max frames to return. Values outside 1..1000 are rejected.
     */
    limit?: number,
    /**
     * Opt in to app-scoped timestamp/event-ID keyset pagination. Omit for the unchanged legacy timestamp-hint contract.
     */
    pagination?: 'keyset_v1',
    /**
     * Opaque page.next_cursor from keyset_v1. Requires pagination=keyset_v1 and the same account, immutable app, wake, normalized since and limit. Selection data, not authorization; pages are live retained reads, not a snapshot.
     */
    cursor?: string,
  }): CancelablePromise<WakeTimelineResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/wakes/{wake_id}/timeline',
      path: {
        'slug': slug,
        'wake_id': wakeId,
      },
      query: {
        'since': since,
        'limit': limit,
        'pagination': pagination,
        'cursor': cursor,
      },
      errors: {
        400: `Malformed query parameter on the wake-timeline read — \`since\` not RFC 3339 or \`limit\` out of range.`,
        401: `code: unauthorized`,
        402: `code: plan_per_app_metrics_not_allowed — the account plan does not include per-app metrics or wake narratives; upgrade to Hobby or above.`,
        404: `No such app (slug) or wake_id is unknown.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the lifecycle timeline for one sidecar.
   * Oldest-first (forward narrative). Returns the sidecar's init-exit,
   * restart, and health-transition frames. The `latest` field is the
   * most recent `wake.sidecar_health` status (`starting`, `healthy`,
   * `unhealthy`, `restarting`, `failed`, `ready`, or `unready`) when one is available.
   *
   * The endpoint is a sub-resource of `/v1/apps/{slug}` and uses the
   * same MFA, scope, per-app rate-limit, and Hobby+ observability gates
   * as the wake timeline. Cross-account rows are dropped by verifying
   * every event's `data.app_id` against the slug's resolved app.
   *
   * @returns SidecarTimelineResponse Sidecar lifecycle frames and the latest health snapshot.
   * @throws ApiError
   */
  public static listSidecarTimeline({
    slug,
    sidecarName,
    since,
    limit = 200,
  }: {
    /**
     * App slug that owns this sidecar timeline (lowercase, kebab-case; per-account unique).
     */
    slug: string,
    /**
     * The sidecar name from the app deployment's sidecar set.
     */
    sidecarName: string,
    /**
     * Only return rows with `at > since` (RFC 3339).
     */
    since?: string,
    /**
     * Max frames to return. Values above 1000 are rejected.
     */
    limit?: number,
  }): CancelablePromise<SidecarTimelineResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/sidecars/{sidecar_name}/timeline',
      path: {
        'slug': slug,
        'sidecar_name': sidecarName,
      },
      query: {
        'since': since,
        'limit': limit,
      },
      errors: {
        400: `Malformed query parameter — \`since\` is not RFC 3339 or \`limit\` is out of range.`,
        401: `code: unauthorized`,
        402: `code: plan_per_app_metrics_not_allowed — the account plan does not include per-app metrics or wake narratives; upgrade to Hobby or above.`,
        404: `No such app (slug) or sidecar timeline is unknown.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Retrieve a stored OpenTelemetry trace.
   * Returns the full span tree for a single trace_id
   * (32-hex, the same as the request's `wake_id`). The trace is
   * sourced from the public edge in-memory ring (24h
   * retention, 100k default cap). When no OTLP endpoint is set
   * the ring is the only source — when OTLP is set, the ring
   * still operates as the customer-facing query layer.
   *
   * Authentication: the `X-Faas-Trace-Auth` header must carry
   * the operator's observer token (env: `FAAS_TRACE_OBSERVER_TOKEN`).
   * The endpoint is gated even when the dashboard session cookie is
   * present — tracing is an operator surface, not a customer one.
   * An empty token disables the endpoint (returns 404).
   *
   * @returns Trace The trace tree.
   * @throws ApiError
   */
  public static getTrace({
    traceId,
  }: {
    /**
     * 32-hex W3C trace_id (or wake_id UUIDv7 hex form).
     */
    traceId: string,
  }): CancelablePromise<Trace> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/traces/{trace_id}',
      path: {
        'trace_id': traceId,
      },
      errors: {
        401: `Missing or wrong observer token. The endpoint is operator-
        gated; the customer-facing dashboard session does not
        grant access.
        `,
        404: `Trace not in the ring (never seen, or evicted by the 24h
        retention sweep / LRU cap).
        `,
      },
    });
  }
}

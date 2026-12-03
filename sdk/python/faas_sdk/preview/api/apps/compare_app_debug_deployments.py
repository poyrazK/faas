from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.debug_compare_request import DebugCompareRequest
from ...models.debug_compare_response import DebugCompareResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: DebugCompareRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/debug/compare".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DebugCompareResponse | Problem | None:
    if response.status_code == 200:
        response_200 = DebugCompareResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DebugCompareResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: DebugCompareRequest,
) -> Response[DebugCompareResponse | Problem]:
    """Per-route latency compare.

     Compares two deployments' per-route latency distributions and returns
    p50/p95/p99, represented request counts, 5xx counts, and slow counts for the same samples.
    Request trace_breakdown with one exact route label to inspect a bounded
    sample for database and outbound HTTP patterns on retained critical paths.
    The default is a shared one-hour window.
    Set an empty before_after object to compare the 30 minutes on each side
    of a verified full traffic handoff. Set both before_after end timestamps
    to select two manual windows of equal requested length. since overrides
    the duration in either mode. until applies only to a shared window.
    Use rollout_stage to list recorded traffic stages for the pair or to
    compare both releases over the same complete minutes of one stage.
    Rollout stage selection replaces since, until, and before_after.
    Set windows to replay the exact effective intervals of a saved comparison.
    A saved rollout also requires its recorded stage ID. The server validates
    the original handoff or stage and returns a conflict if a saved interval
    has fallen outside retention.
    Returns the effective UTC bounds, with retention and settling flags
    for each before/after window.
    Invalid lookbacks, invalid/future until values, and windows wholly
    outside current plan retention are rejected. Reads retained telemetry
    without replaying requests or writing platform state. Plan-gated by
    DebugTelemetryEnabled.

    Args:
        slug (str):
        body (DebugCompareRequest): POST body for /v1/apps/{slug}/debug/compare.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DebugCompareResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: DebugCompareRequest,
) -> DebugCompareResponse | Problem | None:
    """Per-route latency compare.

     Compares two deployments' per-route latency distributions and returns
    p50/p95/p99, represented request counts, 5xx counts, and slow counts for the same samples.
    Request trace_breakdown with one exact route label to inspect a bounded
    sample for database and outbound HTTP patterns on retained critical paths.
    The default is a shared one-hour window.
    Set an empty before_after object to compare the 30 minutes on each side
    of a verified full traffic handoff. Set both before_after end timestamps
    to select two manual windows of equal requested length. since overrides
    the duration in either mode. until applies only to a shared window.
    Use rollout_stage to list recorded traffic stages for the pair or to
    compare both releases over the same complete minutes of one stage.
    Rollout stage selection replaces since, until, and before_after.
    Set windows to replay the exact effective intervals of a saved comparison.
    A saved rollout also requires its recorded stage ID. The server validates
    the original handoff or stage and returns a conflict if a saved interval
    has fallen outside retention.
    Returns the effective UTC bounds, with retention and settling flags
    for each before/after window.
    Invalid lookbacks, invalid/future until values, and windows wholly
    outside current plan retention are rejected. Reads retained telemetry
    without replaying requests or writing platform state. Plan-gated by
    DebugTelemetryEnabled.

    Args:
        slug (str):
        body (DebugCompareRequest): POST body for /v1/apps/{slug}/debug/compare.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DebugCompareResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: DebugCompareRequest,
) -> Response[DebugCompareResponse | Problem]:
    """Per-route latency compare.

     Compares two deployments' per-route latency distributions and returns
    p50/p95/p99, represented request counts, 5xx counts, and slow counts for the same samples.
    Request trace_breakdown with one exact route label to inspect a bounded
    sample for database and outbound HTTP patterns on retained critical paths.
    The default is a shared one-hour window.
    Set an empty before_after object to compare the 30 minutes on each side
    of a verified full traffic handoff. Set both before_after end timestamps
    to select two manual windows of equal requested length. since overrides
    the duration in either mode. until applies only to a shared window.
    Use rollout_stage to list recorded traffic stages for the pair or to
    compare both releases over the same complete minutes of one stage.
    Rollout stage selection replaces since, until, and before_after.
    Set windows to replay the exact effective intervals of a saved comparison.
    A saved rollout also requires its recorded stage ID. The server validates
    the original handoff or stage and returns a conflict if a saved interval
    has fallen outside retention.
    Returns the effective UTC bounds, with retention and settling flags
    for each before/after window.
    Invalid lookbacks, invalid/future until values, and windows wholly
    outside current plan retention are rejected. Reads retained telemetry
    without replaying requests or writing platform state. Plan-gated by
    DebugTelemetryEnabled.

    Args:
        slug (str):
        body (DebugCompareRequest): POST body for /v1/apps/{slug}/debug/compare.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DebugCompareResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: DebugCompareRequest,
) -> DebugCompareResponse | Problem | None:
    """Per-route latency compare.

     Compares two deployments' per-route latency distributions and returns
    p50/p95/p99, represented request counts, 5xx counts, and slow counts for the same samples.
    Request trace_breakdown with one exact route label to inspect a bounded
    sample for database and outbound HTTP patterns on retained critical paths.
    The default is a shared one-hour window.
    Set an empty before_after object to compare the 30 minutes on each side
    of a verified full traffic handoff. Set both before_after end timestamps
    to select two manual windows of equal requested length. since overrides
    the duration in either mode. until applies only to a shared window.
    Use rollout_stage to list recorded traffic stages for the pair or to
    compare both releases over the same complete minutes of one stage.
    Rollout stage selection replaces since, until, and before_after.
    Set windows to replay the exact effective intervals of a saved comparison.
    A saved rollout also requires its recorded stage ID. The server validates
    the original handoff or stage and returns a conflict if a saved interval
    has fallen outside retention.
    Returns the effective UTC bounds, with retention and settling flags
    for each before/after window.
    Invalid lookbacks, invalid/future until values, and windows wholly
    outside current plan retention are rejected. Reads retained telemetry
    without replaying requests or writing platform state. Plan-gated by
    DebugTelemetryEnabled.

    Args:
        slug (str):
        body (DebugCompareRequest): POST body for /v1/apps/{slug}/debug/compare.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DebugCompareResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed

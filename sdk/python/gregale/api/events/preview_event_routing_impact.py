from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.event_routing_impact_request import EventRoutingImpactRequest
from ...models.event_routing_impact_response import EventRoutingImpactResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: EventRoutingImpactRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/event-subscriptions/impact-preview".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> EventRoutingImpactResponse | Problem | None:
    if response.status_code == 200:
        response_200 = EventRoutingImpactResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[EventRoutingImpactResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    body: EventRoutingImpactRequest,
) -> Response[EventRoutingImpactResponse | Problem]:
    """Compare active and proposed subscription routing over retained events.

     Evaluate the active and proposed subscription matchers on a bounded sample
    of retained events within the app's current producer reach. The window uses
    platform acceptance time and is capped at observation time. Counts sum
    subscription matches. Gains and losses count events with more or fewer
    matches in any source and type group. Examples carry receipt links and
    match reasons. Evaluation is read-only and payloads stay on the server.
    Retention and the scan limit determine coverage. Requires app read access.

    Args:
        slug (str):
        body (EventRoutingImpactRequest): A retention window and proposed subscription set for a
            routing comparison.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EventRoutingImpactResponse | Problem]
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
    client: AuthenticatedClient,
    body: EventRoutingImpactRequest,
) -> EventRoutingImpactResponse | Problem | None:
    """Compare active and proposed subscription routing over retained events.

     Evaluate the active and proposed subscription matchers on a bounded sample
    of retained events within the app's current producer reach. The window uses
    platform acceptance time and is capped at observation time. Counts sum
    subscription matches. Gains and losses count events with more or fewer
    matches in any source and type group. Examples carry receipt links and
    match reasons. Evaluation is read-only and payloads stay on the server.
    Retention and the scan limit determine coverage. Requires app read access.

    Args:
        slug (str):
        body (EventRoutingImpactRequest): A retention window and proposed subscription set for a
            routing comparison.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EventRoutingImpactResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient,
    body: EventRoutingImpactRequest,
) -> Response[EventRoutingImpactResponse | Problem]:
    """Compare active and proposed subscription routing over retained events.

     Evaluate the active and proposed subscription matchers on a bounded sample
    of retained events within the app's current producer reach. The window uses
    platform acceptance time and is capped at observation time. Counts sum
    subscription matches. Gains and losses count events with more or fewer
    matches in any source and type group. Examples carry receipt links and
    match reasons. Evaluation is read-only and payloads stay on the server.
    Retention and the scan limit determine coverage. Requires app read access.

    Args:
        slug (str):
        body (EventRoutingImpactRequest): A retention window and proposed subscription set for a
            routing comparison.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EventRoutingImpactResponse | Problem]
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
    client: AuthenticatedClient,
    body: EventRoutingImpactRequest,
) -> EventRoutingImpactResponse | Problem | None:
    """Compare active and proposed subscription routing over retained events.

     Evaluate the active and proposed subscription matchers on a bounded sample
    of retained events within the app's current producer reach. The window uses
    platform acceptance time and is capped at observation time. Counts sum
    subscription matches. Gains and losses count events with more or fewer
    matches in any source and type group. Examples carry receipt links and
    match reasons. Evaluation is read-only and payloads stay on the server.
    Retention and the scan limit determine coverage. Requires app read access.

    Args:
        slug (str):
        body (EventRoutingImpactRequest): A retention window and proposed subscription set for a
            routing comparison.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EventRoutingImpactResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed

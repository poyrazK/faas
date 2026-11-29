from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.app_blocked_egress_response import AppBlockedEgressResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    since: str | Unset = UNSET,
    limit: int | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["since"] = since

    params["limit"] = limit

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/egress/blocked".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AppBlockedEgressResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AppBlockedEgressResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AppBlockedEgressResponse | Problem]:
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
    since: str | Unset = UNSET,
    limit: int | Unset = UNSET,
) -> Response[AppBlockedEgressResponse | Problem]:
    """List outbound connections the egress policy blocked.

     Returns the destinations the app's instances tried to reach and the
    egress policy blocked, grouped by address, port and protocol, most
    recently blocked first. Each destination carries a `reason`, a
    plain-language `detail`, a `fix`, and when a setting would allow it
    the CLI command that changes that setting (`fix_command`).

    The platform records the destination of a blocked attempt, not the
    rule that blocked it; the reason is inferred from the destination
    and the app's current egress settings. Repeats from one instance
    within 10 minutes are logged once. ICMP is not recorded.

    A `since` beyond 7 days or a `limit` above 200 is refused with the
    limit and the value sent.

    Args:
        slug (str):
        since (str | Unset):
        limit (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AppBlockedEgressResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        since=since,
        limit=limit,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    limit: int | Unset = UNSET,
) -> AppBlockedEgressResponse | Problem | None:
    """List outbound connections the egress policy blocked.

     Returns the destinations the app's instances tried to reach and the
    egress policy blocked, grouped by address, port and protocol, most
    recently blocked first. Each destination carries a `reason`, a
    plain-language `detail`, a `fix`, and when a setting would allow it
    the CLI command that changes that setting (`fix_command`).

    The platform records the destination of a blocked attempt, not the
    rule that blocked it; the reason is inferred from the destination
    and the app's current egress settings. Repeats from one instance
    within 10 minutes are logged once. ICMP is not recorded.

    A `since` beyond 7 days or a `limit` above 200 is refused with the
    limit and the value sent.

    Args:
        slug (str):
        since (str | Unset):
        limit (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AppBlockedEgressResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        since=since,
        limit=limit,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    limit: int | Unset = UNSET,
) -> Response[AppBlockedEgressResponse | Problem]:
    """List outbound connections the egress policy blocked.

     Returns the destinations the app's instances tried to reach and the
    egress policy blocked, grouped by address, port and protocol, most
    recently blocked first. Each destination carries a `reason`, a
    plain-language `detail`, a `fix`, and when a setting would allow it
    the CLI command that changes that setting (`fix_command`).

    The platform records the destination of a blocked attempt, not the
    rule that blocked it; the reason is inferred from the destination
    and the app's current egress settings. Repeats from one instance
    within 10 minutes are logged once. ICMP is not recorded.

    A `since` beyond 7 days or a `limit` above 200 is refused with the
    limit and the value sent.

    Args:
        slug (str):
        since (str | Unset):
        limit (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AppBlockedEgressResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        since=since,
        limit=limit,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    limit: int | Unset = UNSET,
) -> AppBlockedEgressResponse | Problem | None:
    """List outbound connections the egress policy blocked.

     Returns the destinations the app's instances tried to reach and the
    egress policy blocked, grouped by address, port and protocol, most
    recently blocked first. Each destination carries a `reason`, a
    plain-language `detail`, a `fix`, and when a setting would allow it
    the CLI command that changes that setting (`fix_command`).

    The platform records the destination of a blocked attempt, not the
    rule that blocked it; the reason is inferred from the destination
    and the app's current egress settings. Repeats from one instance
    within 10 minutes are logged once. ICMP is not recorded.

    A `since` beyond 7 days or a `limit` above 200 is refused with the
    limit and the value sent.

    Args:
        slug (str):
        since (str | Unset):
        limit (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AppBlockedEgressResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            since=since,
            limit=limit,
        )
    ).parsed

from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.edge_waf_emergency_app_response import EdgeWAFEmergencyAppResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/edge-rules/waf-emergency".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> EdgeWAFEmergencyAppResponse | Problem | None:
    if response.status_code == 200:
        response_200 = EdgeWAFEmergencyAppResponse.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[EdgeWAFEmergencyAppResponse | Problem]:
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
) -> Response[EdgeWAFEmergencyAppResponse | Problem]:
    r"""The Gregale WAF emergency rules that check the app's requests.

     Gregale emergency rules are virtual patches for newly published
    exploits. They check every app's requests before the app's own edge
    rules, on every plan. A rule in observe records its matches; a rule in
    block answers 403. Lists the active rules and the rules this app
    excludes. A rule's matches appear in the app's edge rule events as
    \"Gregale emergency rule GM-NNNN\".

    Args:
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EdgeWAFEmergencyAppResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
) -> EdgeWAFEmergencyAppResponse | Problem | None:
    r"""The Gregale WAF emergency rules that check the app's requests.

     Gregale emergency rules are virtual patches for newly published
    exploits. They check every app's requests before the app's own edge
    rules, on every plan. A rule in observe records its matches; a rule in
    block answers 403. Lists the active rules and the rules this app
    excludes. A rule's matches appear in the app's edge rule events as
    \"Gregale emergency rule GM-NNNN\".

    Args:
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EdgeWAFEmergencyAppResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[EdgeWAFEmergencyAppResponse | Problem]:
    r"""The Gregale WAF emergency rules that check the app's requests.

     Gregale emergency rules are virtual patches for newly published
    exploits. They check every app's requests before the app's own edge
    rules, on every plan. A rule in observe records its matches; a rule in
    block answers 403. Lists the active rules and the rules this app
    excludes. A rule's matches appear in the app's edge rule events as
    \"Gregale emergency rule GM-NNNN\".

    Args:
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EdgeWAFEmergencyAppResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
) -> EdgeWAFEmergencyAppResponse | Problem | None:
    r"""The Gregale WAF emergency rules that check the app's requests.

     Gregale emergency rules are virtual patches for newly published
    exploits. They check every app's requests before the app's own edge
    rules, on every plan. A rule in observe records its matches; a rule in
    block answers 403. Lists the active rules and the rules this app
    excludes. A rule's matches appear in the app's edge rule events as
    \"Gregale emergency rule GM-NNNN\".

    Args:
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EdgeWAFEmergencyAppResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
        )
    ).parsed

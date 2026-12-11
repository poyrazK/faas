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
    rule: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion".format(
            slug=quote(str(slug), safe=""),
            rule=quote(str(rule), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> EdgeWAFEmergencyAppResponse | Problem | None:
    if response.status_code == 200:
        response_200 = EdgeWAFEmergencyAppResponse.from_dict(response.json())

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
    rule: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[EdgeWAFEmergencyAppResponse | Problem]:
    """Let an excluded Gregale WAF emergency rule check the app's requests again.

     Removes the app's exclusion of the rule; removing one the app does not have changes nothing.

    Args:
        slug (str):
        rule (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EdgeWAFEmergencyAppResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        rule=rule,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    rule: str,
    *,
    client: AuthenticatedClient | Client,
) -> EdgeWAFEmergencyAppResponse | Problem | None:
    """Let an excluded Gregale WAF emergency rule check the app's requests again.

     Removes the app's exclusion of the rule; removing one the app does not have changes nothing.

    Args:
        slug (str):
        rule (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EdgeWAFEmergencyAppResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        rule=rule,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    rule: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[EdgeWAFEmergencyAppResponse | Problem]:
    """Let an excluded Gregale WAF emergency rule check the app's requests again.

     Removes the app's exclusion of the rule; removing one the app does not have changes nothing.

    Args:
        slug (str):
        rule (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EdgeWAFEmergencyAppResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        rule=rule,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    rule: str,
    *,
    client: AuthenticatedClient | Client,
) -> EdgeWAFEmergencyAppResponse | Problem | None:
    """Let an excluded Gregale WAF emergency rule check the app's requests again.

     Removes the app's exclusion of the rule; removing one the app does not have changes nothing.

    Args:
        slug (str):
        rule (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EdgeWAFEmergencyAppResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            rule=rule,
            client=client,
        )
    ).parsed

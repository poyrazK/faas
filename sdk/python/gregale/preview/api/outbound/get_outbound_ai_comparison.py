from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.ai_comparison import AIComparison
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    route: UUID,
    comparison: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/outbound/ai-routes/{route}/comparisons/{comparison}".format(
            route=quote(str(route), safe=""),
            comparison=quote(str(comparison), safe=""),
        ),
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> AIComparison | Problem | None:
    if response.status_code == 200:
        response_200 = AIComparison.from_dict(response.json())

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

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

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
) -> Response[AIComparison | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    route: UUID,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[AIComparison | Problem]:
    """Read a comparison and its redacted pairs.

     Requires MFA, AI content read and the AI gateway comparison release flag. Runs expire after 30
    minutes.

    Args:
        route (UUID):
        comparison (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AIComparison | Problem]
    """

    kwargs = _get_kwargs(
        route=route,
        comparison=comparison,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    route: UUID,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> AIComparison | Problem | None:
    """Read a comparison and its redacted pairs.

     Requires MFA, AI content read and the AI gateway comparison release flag. Runs expire after 30
    minutes.

    Args:
        route (UUID):
        comparison (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AIComparison | Problem
    """

    return sync_detailed(
        route=route,
        comparison=comparison,
        client=client,
    ).parsed


async def asyncio_detailed(
    route: UUID,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[AIComparison | Problem]:
    """Read a comparison and its redacted pairs.

     Requires MFA, AI content read and the AI gateway comparison release flag. Runs expire after 30
    minutes.

    Args:
        route (UUID):
        comparison (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AIComparison | Problem]
    """

    kwargs = _get_kwargs(
        route=route,
        comparison=comparison,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    route: UUID,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> AIComparison | Problem | None:
    """Read a comparison and its redacted pairs.

     Requires MFA, AI content read and the AI gateway comparison release flag. Runs expire after 30
    minutes.

    Args:
        route (UUID):
        comparison (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AIComparison | Problem
    """

    return (
        await asyncio_detailed(
            route=route,
            comparison=comparison,
            client=client,
        )
    ).parsed

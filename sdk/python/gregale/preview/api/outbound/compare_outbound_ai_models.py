from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.ai_comparison import AIComparison
from ...models.ai_comparison_request import AIComparisonRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    route: UUID,
    *,
    body: AIComparisonRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/outbound/ai-routes/{route}/comparisons".format(
            route=quote(str(route), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AIComparison | Any | Problem | None:
    if response.status_code == 200:
        response_200 = AIComparison.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = AIComparison.from_dict(response.json())

        return response_202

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

    if response.status_code == 409:
        response_409 = cast(Any, None)
        return response_409

    if response.status_code == 429:
        response_429 = cast(Any, None)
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
) -> Response[AIComparison | Any | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    route: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AIComparisonRequest,
) -> Response[AIComparison | Any | Problem]:
    """Inspect a comparison or approve a quoted test run.

     Requires MFA, deploy write, AI content read and the AI gateway comparison release flag. Without a
    quote no inference occurs. Prices use USD millicents.

    Args:
        route (UUID):
        body (AIComparisonRequest): Supply text fixtures or select logged calls by app and
            optional feature. Omit quote to preview.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AIComparison | Any | Problem]
    """

    kwargs = _get_kwargs(
        route=route,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    route: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AIComparisonRequest,
) -> AIComparison | Any | Problem | None:
    """Inspect a comparison or approve a quoted test run.

     Requires MFA, deploy write, AI content read and the AI gateway comparison release flag. Without a
    quote no inference occurs. Prices use USD millicents.

    Args:
        route (UUID):
        body (AIComparisonRequest): Supply text fixtures or select logged calls by app and
            optional feature. Omit quote to preview.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AIComparison | Any | Problem
    """

    return sync_detailed(
        route=route,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    route: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AIComparisonRequest,
) -> Response[AIComparison | Any | Problem]:
    """Inspect a comparison or approve a quoted test run.

     Requires MFA, deploy write, AI content read and the AI gateway comparison release flag. Without a
    quote no inference occurs. Prices use USD millicents.

    Args:
        route (UUID):
        body (AIComparisonRequest): Supply text fixtures or select logged calls by app and
            optional feature. Omit quote to preview.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AIComparison | Any | Problem]
    """

    kwargs = _get_kwargs(
        route=route,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    route: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AIComparisonRequest,
) -> AIComparison | Any | Problem | None:
    """Inspect a comparison or approve a quoted test run.

     Requires MFA, deploy write, AI content read and the AI gateway comparison release flag. Without a
    quote no inference occurs. Prices use USD millicents.

    Args:
        route (UUID):
        body (AIComparisonRequest): Supply text fixtures or select logged calls by app and
            optional feature. Omit quote to preview.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AIComparison | Any | Problem
    """

    return (
        await asyncio_detailed(
            route=route,
            client=client,
            body=body,
        )
    ).parsed

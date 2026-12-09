from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.preview_route_comparison import PreviewRouteComparison
from ...models.problem import Problem
from ...models.staged_preview_route_request import StagedPreviewRouteRequest
from ...types import Response


def _get_kwargs(
    *,
    body: StagedPreviewRouteRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/previews/request-comparison/staged",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PreviewRouteComparison | Problem | None:
    if response.status_code == 200:
        response_200 = PreviewRouteComparison.from_dict(response.json())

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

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
) -> Response[PreviewRouteComparison | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: StagedPreviewRouteRequest,
) -> Response[PreviewRouteComparison | Problem]:
    """Check the original GET on the exact staged production deployment.

     Requires diagnostic and deploy access. Confirms the same route and the
    original deployment for GitHub's recorded merge SHA. The GET runs at
    zero production traffic. An unsuccessful check holds promotion.

    Args:
        body (StagedPreviewRouteRequest): The selected candidate and current serving release for a
            staged route check.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewRouteComparison | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    body: StagedPreviewRouteRequest,
) -> PreviewRouteComparison | Problem | None:
    """Check the original GET on the exact staged production deployment.

     Requires diagnostic and deploy access. Confirms the same route and the
    original deployment for GitHub's recorded merge SHA. The GET runs at
    zero production traffic. An unsuccessful check holds promotion.

    Args:
        body (StagedPreviewRouteRequest): The selected candidate and current serving release for a
            staged route check.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewRouteComparison | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: StagedPreviewRouteRequest,
) -> Response[PreviewRouteComparison | Problem]:
    """Check the original GET on the exact staged production deployment.

     Requires diagnostic and deploy access. Confirms the same route and the
    original deployment for GitHub's recorded merge SHA. The GET runs at
    zero production traffic. An unsuccessful check holds promotion.

    Args:
        body (StagedPreviewRouteRequest): The selected candidate and current serving release for a
            staged route check.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PreviewRouteComparison | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    body: StagedPreviewRouteRequest,
) -> PreviewRouteComparison | Problem | None:
    """Check the original GET on the exact staged production deployment.

     Requires diagnostic and deploy access. Confirms the same route and the
    original deployment for GitHub's recorded merge SHA. The GET runs at
    zero production traffic. An unsuccessful check holds promotion.

    Args:
        body (StagedPreviewRouteRequest): The selected candidate and current serving release for a
            staged route check.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PreviewRouteComparison | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
        )
    ).parsed

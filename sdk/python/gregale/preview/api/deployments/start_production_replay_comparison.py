from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.production_replay_comparison import ProductionReplayComparison
from ...models.production_replay_comparison_request import ProductionReplayComparisonRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    attempt_id: str,
    comparison: UUID,
    *,
    body: ProductionReplayComparisonRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}".format(
            slug=quote(str(slug), safe=""),
            attempt_id=quote(str(attempt_id), safe=""),
            comparison=quote(str(comparison), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProductionReplayComparison | None:
    if response.status_code == 200:
        response_200 = ProductionReplayComparison.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = ProductionReplayComparison.from_dict(response.json())

        return response_202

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
) -> Response[Problem | ProductionReplayComparison]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    attempt_id: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ProductionReplayComparisonRequest,
) -> Response[Problem | ProductionReplayComparison]:
    """Compare the same GET on the last passing and suspect retained releases.

     Requires deploy access and verified email. Reserves both private sandboxes with the same fixture.
    Reuses a comparison ID with the original pair and fixture.

    Args:
        slug (str):
        attempt_id (str):
        comparison (UUID):
        body (ProductionReplayComparisonRequest): Select the production request and releases to
            replay and compare.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProductionReplayComparison]
    """

    kwargs = _get_kwargs(
        slug=slug,
        attempt_id=attempt_id,
        comparison=comparison,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    attempt_id: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ProductionReplayComparisonRequest,
) -> Problem | ProductionReplayComparison | None:
    """Compare the same GET on the last passing and suspect retained releases.

     Requires deploy access and verified email. Reserves both private sandboxes with the same fixture.
    Reuses a comparison ID with the original pair and fixture.

    Args:
        slug (str):
        attempt_id (str):
        comparison (UUID):
        body (ProductionReplayComparisonRequest): Select the production request and releases to
            replay and compare.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProductionReplayComparison
    """

    return sync_detailed(
        slug=slug,
        attempt_id=attempt_id,
        comparison=comparison,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    attempt_id: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ProductionReplayComparisonRequest,
) -> Response[Problem | ProductionReplayComparison]:
    """Compare the same GET on the last passing and suspect retained releases.

     Requires deploy access and verified email. Reserves both private sandboxes with the same fixture.
    Reuses a comparison ID with the original pair and fixture.

    Args:
        slug (str):
        attempt_id (str):
        comparison (UUID):
        body (ProductionReplayComparisonRequest): Select the production request and releases to
            replay and compare.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProductionReplayComparison]
    """

    kwargs = _get_kwargs(
        slug=slug,
        attempt_id=attempt_id,
        comparison=comparison,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    attempt_id: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ProductionReplayComparisonRequest,
) -> Problem | ProductionReplayComparison | None:
    """Compare the same GET on the last passing and suspect retained releases.

     Requires deploy access and verified email. Reserves both private sandboxes with the same fixture.
    Reuses a comparison ID with the original pair and fixture.

    Args:
        slug (str):
        attempt_id (str):
        comparison (UUID):
        body (ProductionReplayComparisonRequest): Select the production request and releases to
            replay and compare.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProductionReplayComparison
    """

    return (
        await asyncio_detailed(
            slug=slug,
            attempt_id=attempt_id,
            comparison=comparison,
            client=client,
            body=body,
        )
    ).parsed

from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.rollback_health_recheck_request import RollbackHealthRecheckRequest
from ...models.rollback_operation import RollbackOperation
from ...types import Response


def _get_kwargs(
    slug: str,
    operation: UUID,
    *,
    body: RollbackHealthRecheckRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/rollbacks/{operation}/recheck".format(
            slug=quote(str(slug), safe=""),
            operation=quote(str(operation), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Problem | RollbackOperation:
    if response.status_code == 202:
        response_202 = RollbackOperation.from_dict(response.json())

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

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | RollbackOperation]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RollbackHealthRecheckRequest,
) -> Response[Problem | RollbackOperation]:
    """Retry failed production health checks for a code rollback.

     Requires deploy access. Reuses the original verification policy and GET paths. The restored
    deployment must still serve all production traffic. This operation never changes routing.

    Args:
        slug (str):
        operation (UUID):
        body (RollbackHealthRecheckRequest): The failed verification run to retry with its
            original health policy.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RollbackOperation]
    """

    kwargs = _get_kwargs(
        slug=slug,
        operation=operation,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RollbackHealthRecheckRequest,
) -> Problem | RollbackOperation | None:
    """Retry failed production health checks for a code rollback.

     Requires deploy access. Reuses the original verification policy and GET paths. The restored
    deployment must still serve all production traffic. This operation never changes routing.

    Args:
        slug (str):
        operation (UUID):
        body (RollbackHealthRecheckRequest): The failed verification run to retry with its
            original health policy.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RollbackOperation
    """

    return sync_detailed(
        slug=slug,
        operation=operation,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RollbackHealthRecheckRequest,
) -> Response[Problem | RollbackOperation]:
    """Retry failed production health checks for a code rollback.

     Requires deploy access. Reuses the original verification policy and GET paths. The restored
    deployment must still serve all production traffic. This operation never changes routing.

    Args:
        slug (str):
        operation (UUID):
        body (RollbackHealthRecheckRequest): The failed verification run to retry with its
            original health policy.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RollbackOperation]
    """

    kwargs = _get_kwargs(
        slug=slug,
        operation=operation,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: RollbackHealthRecheckRequest,
) -> Problem | RollbackOperation | None:
    """Retry failed production health checks for a code rollback.

     Requires deploy access. Reuses the original verification policy and GET paths. The restored
    deployment must still serve all production traffic. This operation never changes routing.

    Args:
        slug (str):
        operation (UUID):
        body (RollbackHealthRecheckRequest): The failed verification run to retry with its
            original health policy.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RollbackOperation
    """

    return (
        await asyncio_detailed(
            slug=slug,
            operation=operation,
            client=client,
            body=body,
        )
    ).parsed

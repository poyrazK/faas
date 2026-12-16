from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.rollback_operation import RollbackOperation
from ...types import Response


def _get_kwargs(
    slug: str,
    operation: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/rollbacks/{operation}/cancel".format(
            slug=quote(str(slug), safe=""),
            operation=quote(str(operation), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RollbackOperation | None:
    if response.status_code == 200:
        response_200 = RollbackOperation.from_dict(response.json())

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
) -> Response[Problem | RollbackOperation]:
    """Cancel a pending checked app rollback, including a partial traffic split.

     Requires deploy access. Cancelling at 10% or 50% restores the previous deployment if the split is
    unchanged. The restoration field reports gateway acknowledgement. Repeated cancellation returns the
    original receipt. After cutover, use undo if eligible.

    Args:
        slug (str):
        operation (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RollbackOperation]
    """

    kwargs = _get_kwargs(
        slug=slug,
        operation=operation,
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
) -> Problem | RollbackOperation | None:
    """Cancel a pending checked app rollback, including a partial traffic split.

     Requires deploy access. Cancelling at 10% or 50% restores the previous deployment if the split is
    unchanged. The restoration field reports gateway acknowledgement. Repeated cancellation returns the
    original receipt. After cutover, use undo if eligible.

    Args:
        slug (str):
        operation (UUID):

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
    ).parsed


async def asyncio_detailed(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | RollbackOperation]:
    """Cancel a pending checked app rollback, including a partial traffic split.

     Requires deploy access. Cancelling at 10% or 50% restores the previous deployment if the split is
    unchanged. The restoration field reports gateway acknowledgement. Repeated cancellation returns the
    original receipt. After cutover, use undo if eligible.

    Args:
        slug (str):
        operation (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RollbackOperation]
    """

    kwargs = _get_kwargs(
        slug=slug,
        operation=operation,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    operation: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | RollbackOperation | None:
    """Cancel a pending checked app rollback, including a partial traffic split.

     Requires deploy access. Cancelling at 10% or 50% restores the previous deployment if the split is
    unchanged. The restoration field reports gateway acknowledgement. Repeated cancellation returns the
    original receipt. After cutover, use undo if eligible.

    Args:
        slug (str):
        operation (UUID):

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
        )
    ).parsed

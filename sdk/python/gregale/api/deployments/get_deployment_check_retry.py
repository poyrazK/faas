from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.deployment_check_retry import DeploymentCheckRetry
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    retry_id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/deployments/{id}/check-retries/{retry_id}".format(
            id=quote(str(id), safe=""),
            retry_id=quote(str(retry_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DeploymentCheckRetry | Problem | None:
    if response.status_code == 200:
        response_200 = DeploymentCheckRetry.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DeploymentCheckRetry | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    retry_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[DeploymentCheckRetry | Problem]:
    """Resume a staged deployment check retry receipt.

     Observes a newer attempt for the reviewed GitHub job, including after an interrupted response.
    Reading a receipt never sends a rerun.

    Args:
        id (str):
        retry_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentCheckRetry | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        retry_id=retry_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    retry_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> DeploymentCheckRetry | Problem | None:
    """Resume a staged deployment check retry receipt.

     Observes a newer attempt for the reviewed GitHub job, including after an interrupted response.
    Reading a receipt never sends a rerun.

    Args:
        id (str):
        retry_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentCheckRetry | Problem
    """

    return sync_detailed(
        id=id,
        retry_id=retry_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: str,
    retry_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[DeploymentCheckRetry | Problem]:
    """Resume a staged deployment check retry receipt.

     Observes a newer attempt for the reviewed GitHub job, including after an interrupted response.
    Reading a receipt never sends a rerun.

    Args:
        id (str):
        retry_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentCheckRetry | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        retry_id=retry_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    retry_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> DeploymentCheckRetry | Problem | None:
    """Resume a staged deployment check retry receipt.

     Observes a newer attempt for the reviewed GitHub job, including after an interrupted response.
    Reading a receipt never sends a rerun.

    Args:
        id (str):
        retry_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentCheckRetry | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            retry_id=retry_id,
            client=client,
        )
    ).parsed

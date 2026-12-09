from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_environment_backup_batch import ProjectEnvironmentBackupBatch
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            batch_id=quote(str(batch_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectEnvironmentBackupBatch:
    if response.status_code == 200:
        response_200 = ProjectEnvironmentBackupBatch.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProjectEnvironmentBackupBatch]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ProjectEnvironmentBackupBatch]:
    """Read backup batch progress and the current verdict when finished (organization scope).

    Args:
        organization (str):
        slug (str):
        environment (str):
        batch_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupBatch]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        batch_id=batch_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ProjectEnvironmentBackupBatch | None:
    """Read backup batch progress and the current verdict when finished (organization scope).

    Args:
        organization (str):
        slug (str):
        environment (str):
        batch_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupBatch
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        batch_id=batch_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ProjectEnvironmentBackupBatch]:
    """Read backup batch progress and the current verdict when finished (organization scope).

    Args:
        organization (str):
        slug (str):
        environment (str):
        batch_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupBatch]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        batch_id=batch_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    batch_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ProjectEnvironmentBackupBatch | None:
    """Read backup batch progress and the current verdict when finished (organization scope).

    Args:
        organization (str):
        slug (str):
        environment (str):
        batch_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupBatch
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            batch_id=batch_id,
            client=client,
        )
    ).parsed

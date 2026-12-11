from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_environment_backup_check_response import ProjectEnvironmentBackupCheckResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    *,
    max_age: str | Unset = UNSET,
    database_id: UUID | Unset = UNSET,
    refresh_id: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["max_age"] = max_age

    json_database_id: str | Unset = UNSET
    if not isinstance(database_id, Unset):
        json_database_id = str(database_id)
    params["database_id"] = json_database_id

    json_refresh_id: str | Unset = UNSET
    if not isinstance(refresh_id, Unset):
        json_refresh_id = str(refresh_id)
    params["refresh_id"] = json_refresh_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-check".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectEnvironmentBackupCheckResponse | None:
    if response.status_code == 200:
        response_200 = ProjectEnvironmentBackupCheckResponse.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProjectEnvironmentBackupCheckResponse]:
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
    *,
    client: AuthenticatedClient | Client,
    max_age: str | Unset = UNSET,
    database_id: UUID | Unset = UNSET,
    refresh_id: UUID | Unset = UNSET,
) -> Response[Problem | ProjectEnvironmentBackupCheckResponse]:
    """Check portable PostgreSQL backups for a destination environment (organization scope).

     This operation applies to the selected organization.
    Read-only verdict using the destination's bound workloads and the
    same latest-delivery freshness rules as promotion admission. Requires
    project environment read access, PostgreSQL read access, and native
    PostgreSQL operations preview. No source environment is required.

    Args:
        organization (str):
        slug (str):
        environment (str):
        max_age (str | Unset):  Example: 24h.
        database_id (UUID | Unset):
        refresh_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupCheckResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        max_age=max_age,
        database_id=database_id,
        refresh_id=refresh_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str | Unset = UNSET,
    database_id: UUID | Unset = UNSET,
    refresh_id: UUID | Unset = UNSET,
) -> Problem | ProjectEnvironmentBackupCheckResponse | None:
    """Check portable PostgreSQL backups for a destination environment (organization scope).

     This operation applies to the selected organization.
    Read-only verdict using the destination's bound workloads and the
    same latest-delivery freshness rules as promotion admission. Requires
    project environment read access, PostgreSQL read access, and native
    PostgreSQL operations preview. No source environment is required.

    Args:
        organization (str):
        slug (str):
        environment (str):
        max_age (str | Unset):  Example: 24h.
        database_id (UUID | Unset):
        refresh_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupCheckResponse
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        client=client,
        max_age=max_age,
        database_id=database_id,
        refresh_id=refresh_id,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str | Unset = UNSET,
    database_id: UUID | Unset = UNSET,
    refresh_id: UUID | Unset = UNSET,
) -> Response[Problem | ProjectEnvironmentBackupCheckResponse]:
    """Check portable PostgreSQL backups for a destination environment (organization scope).

     This operation applies to the selected organization.
    Read-only verdict using the destination's bound workloads and the
    same latest-delivery freshness rules as promotion admission. Requires
    project environment read access, PostgreSQL read access, and native
    PostgreSQL operations preview. No source environment is required.

    Args:
        organization (str):
        slug (str):
        environment (str):
        max_age (str | Unset):  Example: 24h.
        database_id (UUID | Unset):
        refresh_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupCheckResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        max_age=max_age,
        database_id=database_id,
        refresh_id=refresh_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str | Unset = UNSET,
    database_id: UUID | Unset = UNSET,
    refresh_id: UUID | Unset = UNSET,
) -> Problem | ProjectEnvironmentBackupCheckResponse | None:
    """Check portable PostgreSQL backups for a destination environment (organization scope).

     This operation applies to the selected organization.
    Read-only verdict using the destination's bound workloads and the
    same latest-delivery freshness rules as promotion admission. Requires
    project environment read access, PostgreSQL read access, and native
    PostgreSQL operations preview. No source environment is required.

    Args:
        organization (str):
        slug (str):
        environment (str):
        max_age (str | Unset):  Example: 24h.
        database_id (UUID | Unset):
        refresh_id (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupCheckResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            client=client,
            max_age=max_age,
            database_id=database_id,
            refresh_id=refresh_id,
        )
    ).parsed

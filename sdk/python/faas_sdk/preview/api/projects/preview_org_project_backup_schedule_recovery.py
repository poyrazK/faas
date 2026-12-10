from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_backup_schedule_recovery_preview import ProjectBackupScheduleRecoveryPreview
from ...types import UNSET, Response


def _get_kwargs(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    database: str,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["database"] = database

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-preview".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            plan_id=quote(str(plan_id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectBackupScheduleRecoveryPreview | None:
    if response.status_code == 200:
        response_200 = ProjectBackupScheduleRecoveryPreview.from_dict(response.json())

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
) -> Response[Problem | ProjectBackupScheduleRecoveryPreview]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    database: str,
) -> Response[Problem | ProjectBackupScheduleRecoveryPreview]:
    """Preview recovery for a reviewed PostgreSQL backup delivery failure (organization scope).

     This operation applies to the selected organization.
    Check the recorded first run, its current schedule revision, active
    backup work, and the private destination. A ready result includes the
    existing refresh plan digest and an explicit approval request. This read
    requires project and PostgreSQL read access, PostgreSQL management, and
    storage write access.

    Args:
        organization (str):
        slug (str):
        plan_id (UUID):
        database (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleRecoveryPreview]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        plan_id=plan_id,
        database=database,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    database: str,
) -> Problem | ProjectBackupScheduleRecoveryPreview | None:
    """Preview recovery for a reviewed PostgreSQL backup delivery failure (organization scope).

     This operation applies to the selected organization.
    Check the recorded first run, its current schedule revision, active
    backup work, and the private destination. A ready result includes the
    existing refresh plan digest and an explicit approval request. This read
    requires project and PostgreSQL read access, PostgreSQL management, and
    storage write access.

    Args:
        organization (str):
        slug (str):
        plan_id (UUID):
        database (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleRecoveryPreview
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        plan_id=plan_id,
        client=client,
        database=database,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    database: str,
) -> Response[Problem | ProjectBackupScheduleRecoveryPreview]:
    """Preview recovery for a reviewed PostgreSQL backup delivery failure (organization scope).

     This operation applies to the selected organization.
    Check the recorded first run, its current schedule revision, active
    backup work, and the private destination. A ready result includes the
    existing refresh plan digest and an explicit approval request. This read
    requires project and PostgreSQL read access, PostgreSQL management, and
    storage write access.

    Args:
        organization (str):
        slug (str):
        plan_id (UUID):
        database (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectBackupScheduleRecoveryPreview]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        plan_id=plan_id,
        database=database,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    plan_id: UUID,
    *,
    client: AuthenticatedClient | Client,
    database: str,
) -> Problem | ProjectBackupScheduleRecoveryPreview | None:
    """Preview recovery for a reviewed PostgreSQL backup delivery failure (organization scope).

     This operation applies to the selected organization.
    Check the recorded first run, its current schedule revision, active
    backup work, and the private destination. A ready result includes the
    existing refresh plan digest and an explicit approval request. This read
    requires project and PostgreSQL read access, PostgreSQL management, and
    storage write access.

    Args:
        organization (str):
        slug (str):
        plan_id (UUID):
        database (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectBackupScheduleRecoveryPreview
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            plan_id=plan_id,
            client=client,
            database=database,
        )
    ).parsed

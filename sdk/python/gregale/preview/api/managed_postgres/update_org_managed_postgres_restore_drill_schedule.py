from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_restore_drill_schedule import ManagedPostgresRestoreDrillSchedule
from ...models.problem import Problem
from ...models.update_managed_postgres_restore_drill_schedule_request import (
    UpdateManagedPostgresRestoreDrillScheduleRequest,
)
from ...types import Response


def _get_kwargs(
    organization: str,
    id: str,
    *,
    body: UpdateManagedPostgresRestoreDrillScheduleRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "patch",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresRestoreDrillSchedule | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresRestoreDrillSchedule.from_dict(response.json())

        return response_200

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresRestoreDrillSchedule | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: UpdateManagedPostgresRestoreDrillScheduleRequest,
) -> Response[ManagedPostgresRestoreDrillSchedule | Problem]:
    """Apply a reviewed organization restore drill schedule update

     Requires a regular organization credential with managed PostgreSQL manage permission. Submit the
    active schedule revision. Preserve saved checks by omitting check changes or provide reviewed
    replacements and their digest. Use clear_checks to remove the checks.

    Args:
        organization (str):
        id (str):
        body (UpdateManagedPostgresRestoreDrillScheduleRequest): Edits an active restore drill
            schedule. Supply a cadence, replacement checks with a review digest, or clear_checks true.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillSchedule | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: UpdateManagedPostgresRestoreDrillScheduleRequest,
) -> ManagedPostgresRestoreDrillSchedule | Problem | None:
    """Apply a reviewed organization restore drill schedule update

     Requires a regular organization credential with managed PostgreSQL manage permission. Submit the
    active schedule revision. Preserve saved checks by omitting check changes or provide reviewed
    replacements and their digest. Use clear_checks to remove the checks.

    Args:
        organization (str):
        id (str):
        body (UpdateManagedPostgresRestoreDrillScheduleRequest): Edits an active restore drill
            schedule. Supply a cadence, replacement checks with a review digest, or clear_checks true.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillSchedule | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: UpdateManagedPostgresRestoreDrillScheduleRequest,
) -> Response[ManagedPostgresRestoreDrillSchedule | Problem]:
    """Apply a reviewed organization restore drill schedule update

     Requires a regular organization credential with managed PostgreSQL manage permission. Submit the
    active schedule revision. Preserve saved checks by omitting check changes or provide reviewed
    replacements and their digest. Use clear_checks to remove the checks.

    Args:
        organization (str):
        id (str):
        body (UpdateManagedPostgresRestoreDrillScheduleRequest): Edits an active restore drill
            schedule. Supply a cadence, replacement checks with a review digest, or clear_checks true.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillSchedule | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: UpdateManagedPostgresRestoreDrillScheduleRequest,
) -> ManagedPostgresRestoreDrillSchedule | Problem | None:
    """Apply a reviewed organization restore drill schedule update

     Requires a regular organization credential with managed PostgreSQL manage permission. Submit the
    active schedule revision. Preserve saved checks by omitting check changes or provide reviewed
    replacements and their digest. Use clear_checks to remove the checks.

    Args:
        organization (str):
        id (str):
        body (UpdateManagedPostgresRestoreDrillScheduleRequest): Edits an active restore drill
            schedule. Supply a cadence, replacement checks with a review digest, or clear_checks true.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillSchedule | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            body=body,
        )
    ).parsed

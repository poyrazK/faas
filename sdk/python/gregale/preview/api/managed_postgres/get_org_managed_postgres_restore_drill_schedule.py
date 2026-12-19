from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_restore_drill_schedule import ManagedPostgresRestoreDrillSchedule
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    id: str,
    *,
    every_seconds: int | Unset = UNSET,
    clear_checks: bool | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["every_seconds"] = every_seconds

    params["clear_checks"] = clear_checks

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/schedule".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresRestoreDrillSchedule | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresRestoreDrillSchedule.from_dict(response.json())

        return response_200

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
    every_seconds: int | Unset = UNSET,
    clear_checks: bool | Unset = UNSET,
) -> Response[ManagedPostgresRestoreDrillSchedule | Problem]:
    """Read the restore drill schedule for an organization database

     Requires managed PostgreSQL read permission. Returns recorded scheduling and drill evidence without
    contacting the database. Supply every_seconds or clear_checks to preview a partial update
    (organization restore drill runs schedule read).

    Args:
        organization (str):
        id (str):
        every_seconds (int | Unset):
        clear_checks (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillSchedule | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        every_seconds=every_seconds,
        clear_checks=clear_checks,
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
    every_seconds: int | Unset = UNSET,
    clear_checks: bool | Unset = UNSET,
) -> ManagedPostgresRestoreDrillSchedule | Problem | None:
    """Read the restore drill schedule for an organization database

     Requires managed PostgreSQL read permission. Returns recorded scheduling and drill evidence without
    contacting the database. Supply every_seconds or clear_checks to preview a partial update
    (organization restore drill runs schedule read).

    Args:
        organization (str):
        id (str):
        every_seconds (int | Unset):
        clear_checks (bool | Unset):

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
        every_seconds=every_seconds,
        clear_checks=clear_checks,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    every_seconds: int | Unset = UNSET,
    clear_checks: bool | Unset = UNSET,
) -> Response[ManagedPostgresRestoreDrillSchedule | Problem]:
    """Read the restore drill schedule for an organization database

     Requires managed PostgreSQL read permission. Returns recorded scheduling and drill evidence without
    contacting the database. Supply every_seconds or clear_checks to preview a partial update
    (organization restore drill runs schedule read).

    Args:
        organization (str):
        id (str):
        every_seconds (int | Unset):
        clear_checks (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillSchedule | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        every_seconds=every_seconds,
        clear_checks=clear_checks,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    every_seconds: int | Unset = UNSET,
    clear_checks: bool | Unset = UNSET,
) -> ManagedPostgresRestoreDrillSchedule | Problem | None:
    """Read the restore drill schedule for an organization database

     Requires managed PostgreSQL read permission. Returns recorded scheduling and drill evidence without
    contacting the database. Supply every_seconds or clear_checks to preview a partial update
    (organization restore drill runs schedule read).

    Args:
        organization (str):
        id (str):
        every_seconds (int | Unset):
        clear_checks (bool | Unset):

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
            every_seconds=every_seconds,
            clear_checks=clear_checks,
        )
    ).parsed

import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_restore_drill_plan import ManagedPostgresRestoreDrillPlan
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    id: str,
    *,
    point_in_time: datetime.datetime | Unset = UNSET,
    expect_table: str | Unset = UNSET,
    app_rehearsal: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_point_in_time: str | Unset = UNSET
    if not isinstance(point_in_time, Unset):
        json_point_in_time = point_in_time.isoformat()
    params["point_in_time"] = json_point_in_time

    params["expect_table"] = expect_table

    params["app_rehearsal"] = app_rehearsal

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/plan".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresRestoreDrillPlan | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresRestoreDrillPlan.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresRestoreDrillPlan | Problem]:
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
    point_in_time: datetime.datetime | Unset = UNSET,
    expect_table: str | Unset = UNSET,
    app_rehearsal: bool | Unset = False,
) -> Response[ManagedPostgresRestoreDrillPlan | Problem]:
    """Plan a restore drill for an organization database

     Checks the selected organization database's restore bounds and its owner's current branch allowance
    without provisioning a copy. Organization members need managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        point_in_time (datetime.datetime | Unset):
        expect_table (str | Unset):
        app_rehearsal (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillPlan | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        point_in_time=point_in_time,
        expect_table=expect_table,
        app_rehearsal=app_rehearsal,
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
    point_in_time: datetime.datetime | Unset = UNSET,
    expect_table: str | Unset = UNSET,
    app_rehearsal: bool | Unset = False,
) -> ManagedPostgresRestoreDrillPlan | Problem | None:
    """Plan a restore drill for an organization database

     Checks the selected organization database's restore bounds and its owner's current branch allowance
    without provisioning a copy. Organization members need managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        point_in_time (datetime.datetime | Unset):
        expect_table (str | Unset):
        app_rehearsal (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillPlan | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        client=client,
        point_in_time=point_in_time,
        expect_table=expect_table,
        app_rehearsal=app_rehearsal,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    point_in_time: datetime.datetime | Unset = UNSET,
    expect_table: str | Unset = UNSET,
    app_rehearsal: bool | Unset = False,
) -> Response[ManagedPostgresRestoreDrillPlan | Problem]:
    """Plan a restore drill for an organization database

     Checks the selected organization database's restore bounds and its owner's current branch allowance
    without provisioning a copy. Organization members need managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        point_in_time (datetime.datetime | Unset):
        expect_table (str | Unset):
        app_rehearsal (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillPlan | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        point_in_time=point_in_time,
        expect_table=expect_table,
        app_rehearsal=app_rehearsal,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    point_in_time: datetime.datetime | Unset = UNSET,
    expect_table: str | Unset = UNSET,
    app_rehearsal: bool | Unset = False,
) -> ManagedPostgresRestoreDrillPlan | Problem | None:
    """Plan a restore drill for an organization database

     Checks the selected organization database's restore bounds and its owner's current branch allowance
    without provisioning a copy. Organization members need managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        point_in_time (datetime.datetime | Unset):
        expect_table (str | Unset):
        app_rehearsal (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillPlan | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            point_in_time=point_in_time,
            expect_table=expect_table,
            app_rehearsal=app_rehearsal,
        )
    ).parsed

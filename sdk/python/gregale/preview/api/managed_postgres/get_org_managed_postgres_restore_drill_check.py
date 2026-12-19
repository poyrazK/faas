from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_restore_drill_check import ManagedPostgresRestoreDrillCheck
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    id: str,
    *,
    max_age: str,
    require_scheduled_checks: bool | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["max_age"] = max_age

    params["require_scheduled_checks"] = require_scheduled_checks

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/check".format(
            organization=quote(str(organization), safe=""),
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresRestoreDrillCheck | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresRestoreDrillCheck.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresRestoreDrillCheck | Problem]:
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
    max_age: str,
    require_scheduled_checks: bool | Unset = UNSET,
) -> Response[ManagedPostgresRestoreDrillCheck | Problem]:
    """Check restore drill freshness for an organization database

     Reports whether the latest recorded drill for the selected organization database meets the requested
    age limit. Organization members need managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        max_age (str):
        require_scheduled_checks (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillCheck | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        max_age=max_age,
        require_scheduled_checks=require_scheduled_checks,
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
    max_age: str,
    require_scheduled_checks: bool | Unset = UNSET,
) -> ManagedPostgresRestoreDrillCheck | Problem | None:
    """Check restore drill freshness for an organization database

     Reports whether the latest recorded drill for the selected organization database meets the requested
    age limit. Organization members need managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        max_age (str):
        require_scheduled_checks (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillCheck | Problem
    """

    return sync_detailed(
        organization=organization,
        id=id,
        client=client,
        max_age=max_age,
        require_scheduled_checks=require_scheduled_checks,
    ).parsed


async def asyncio_detailed(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str,
    require_scheduled_checks: bool | Unset = UNSET,
) -> Response[ManagedPostgresRestoreDrillCheck | Problem]:
    """Check restore drill freshness for an organization database

     Reports whether the latest recorded drill for the selected organization database meets the requested
    age limit. Organization members need managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        max_age (str):
        require_scheduled_checks (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillCheck | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        id=id,
        max_age=max_age,
        require_scheduled_checks=require_scheduled_checks,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str,
    require_scheduled_checks: bool | Unset = UNSET,
) -> ManagedPostgresRestoreDrillCheck | Problem | None:
    """Check restore drill freshness for an organization database

     Reports whether the latest recorded drill for the selected organization database meets the requested
    age limit. Organization members need managed PostgreSQL read permission.

    Args:
        organization (str):
        id (str):
        max_age (str):
        require_scheduled_checks (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillCheck | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            max_age=max_age,
            require_scheduled_checks=require_scheduled_checks,
        )
    ).parsed

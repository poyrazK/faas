from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun
from ...models.problem import Problem
from ...models.start_managed_postgres_restore_drill_request import StartManagedPostgresRestoreDrillRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    id: str,
    *,
    body: StartManagedPostgresRestoreDrillRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs".format(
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
) -> ManagedPostgresRestoreDrillRun | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresRestoreDrillRun.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = ManagedPostgresRestoreDrillRun.from_dict(response.json())

        return response_202

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresRestoreDrillRun | Problem]:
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
    body: StartManagedPostgresRestoreDrillRequest,
) -> Response[ManagedPostgresRestoreDrillRun | Problem]:
    """Start a PostgreSQL restore drill for an organization database

     An authorized organization manager starts a SQL check on a temporary copy in the same organization.
    The caller's run ID and inputs identify retries.

    Args:
        organization (str):
        id (str):
        body (StartManagedPostgresRestoreDrillRequest): Point-in-time restore and bounded SQL
            check of a temporary copy.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillRun | Problem]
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
    body: StartManagedPostgresRestoreDrillRequest,
) -> ManagedPostgresRestoreDrillRun | Problem | None:
    """Start a PostgreSQL restore drill for an organization database

     An authorized organization manager starts a SQL check on a temporary copy in the same organization.
    The caller's run ID and inputs identify retries.

    Args:
        organization (str):
        id (str):
        body (StartManagedPostgresRestoreDrillRequest): Point-in-time restore and bounded SQL
            check of a temporary copy.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillRun | Problem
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
    body: StartManagedPostgresRestoreDrillRequest,
) -> Response[ManagedPostgresRestoreDrillRun | Problem]:
    """Start a PostgreSQL restore drill for an organization database

     An authorized organization manager starts a SQL check on a temporary copy in the same organization.
    The caller's run ID and inputs identify retries.

    Args:
        organization (str):
        id (str):
        body (StartManagedPostgresRestoreDrillRequest): Point-in-time restore and bounded SQL
            check of a temporary copy.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRestoreDrillRun | Problem]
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
    body: StartManagedPostgresRestoreDrillRequest,
) -> ManagedPostgresRestoreDrillRun | Problem | None:
    """Start a PostgreSQL restore drill for an organization database

     An authorized organization manager starts a SQL check on a temporary copy in the same organization.
    The caller's run ID and inputs identify retries.

    Args:
        organization (str):
        id (str):
        body (StartManagedPostgresRestoreDrillRequest): Point-in-time restore and bounded SQL
            check of a temporary copy.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRestoreDrillRun | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            body=body,
        )
    ).parsed

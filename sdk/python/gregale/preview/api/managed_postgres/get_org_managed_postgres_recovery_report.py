from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_recovery_report import ManagedPostgresRecoveryReport
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    *,
    max_age: str | Unset = "7d",
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["max_age"] = max_age

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/postgres/recovery".format(
            organization=quote(str(organization), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ManagedPostgresRecoveryReport | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresRecoveryReport.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresRecoveryReport | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str | Unset = "7d",
) -> Response[ManagedPostgresRecoveryReport | Problem]:
    """Read the organization PostgreSQL recovery report

     Reports recorded restore drill evidence and schedule blockers for the authorized managed PostgreSQL
    inventory. Requires managed PostgreSQL read permission (organization recovery read).

    Args:
        organization (str):
        max_age (str | Unset):  Default: '7d'.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRecoveryReport | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        max_age=max_age,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str | Unset = "7d",
) -> ManagedPostgresRecoveryReport | Problem | None:
    """Read the organization PostgreSQL recovery report

     Reports recorded restore drill evidence and schedule blockers for the authorized managed PostgreSQL
    inventory. Requires managed PostgreSQL read permission (organization recovery read).

    Args:
        organization (str):
        max_age (str | Unset):  Default: '7d'.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRecoveryReport | Problem
    """

    return sync_detailed(
        organization=organization,
        client=client,
        max_age=max_age,
    ).parsed


async def asyncio_detailed(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str | Unset = "7d",
) -> Response[ManagedPostgresRecoveryReport | Problem]:
    """Read the organization PostgreSQL recovery report

     Reports recorded restore drill evidence and schedule blockers for the authorized managed PostgreSQL
    inventory. Requires managed PostgreSQL read permission (organization recovery read).

    Args:
        organization (str):
        max_age (str | Unset):  Default: '7d'.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRecoveryReport | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        max_age=max_age,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    *,
    client: AuthenticatedClient | Client,
    max_age: str | Unset = "7d",
) -> ManagedPostgresRecoveryReport | Problem | None:
    """Read the organization PostgreSQL recovery report

     Reports recorded restore drill evidence and schedule blockers for the authorized managed PostgreSQL
    inventory. Requires managed PostgreSQL read permission (organization recovery read).

    Args:
        organization (str):
        max_age (str | Unset):  Default: '7d'.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRecoveryReport | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            client=client,
            max_age=max_age,
        )
    ).parsed

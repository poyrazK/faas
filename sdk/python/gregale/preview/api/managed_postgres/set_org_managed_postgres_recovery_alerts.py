from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.managed_postgres_recovery_alert_policy import ManagedPostgresRecoveryAlertPolicy
from ...models.managed_postgres_recovery_alerts import ManagedPostgresRecoveryAlerts
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    id: str,
    *,
    body: ManagedPostgresRecoveryAlertPolicy,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/orgs/{organization}/postgres/databases/{id}/restore-drill-runs/alerts".format(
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
) -> ManagedPostgresRecoveryAlerts | Problem:
    if response.status_code == 200:
        response_200 = ManagedPostgresRecoveryAlerts.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ManagedPostgresRecoveryAlerts | Problem]:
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
    body: ManagedPostgresRecoveryAlertPolicy,
) -> Response[ManagedPostgresRecoveryAlerts | Problem]:
    """Enable or update PostgreSQL recovery alerts (organization scope).

     Sets the alert policy for verified-owner email. Requires managed PostgreSQL manage permission and a
    verified email (organization restore drill runs alerts update).

    Args:
        organization (str):
        id (str):
        body (ManagedPostgresRecoveryAlertPolicy): Evidence requirements, freshness, schedule-
            blocker and portable backup thresholds for recovery alerts.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRecoveryAlerts | Problem]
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
    body: ManagedPostgresRecoveryAlertPolicy,
) -> ManagedPostgresRecoveryAlerts | Problem | None:
    """Enable or update PostgreSQL recovery alerts (organization scope).

     Sets the alert policy for verified-owner email. Requires managed PostgreSQL manage permission and a
    verified email (organization restore drill runs alerts update).

    Args:
        organization (str):
        id (str):
        body (ManagedPostgresRecoveryAlertPolicy): Evidence requirements, freshness, schedule-
            blocker and portable backup thresholds for recovery alerts.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRecoveryAlerts | Problem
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
    body: ManagedPostgresRecoveryAlertPolicy,
) -> Response[ManagedPostgresRecoveryAlerts | Problem]:
    """Enable or update PostgreSQL recovery alerts (organization scope).

     Sets the alert policy for verified-owner email. Requires managed PostgreSQL manage permission and a
    verified email (organization restore drill runs alerts update).

    Args:
        organization (str):
        id (str):
        body (ManagedPostgresRecoveryAlertPolicy): Evidence requirements, freshness, schedule-
            blocker and portable backup thresholds for recovery alerts.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ManagedPostgresRecoveryAlerts | Problem]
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
    body: ManagedPostgresRecoveryAlertPolicy,
) -> ManagedPostgresRecoveryAlerts | Problem | None:
    """Enable or update PostgreSQL recovery alerts (organization scope).

     Sets the alert policy for verified-owner email. Requires managed PostgreSQL manage permission and a
    verified email (organization restore drill runs alerts update).

    Args:
        organization (str):
        id (str):
        body (ManagedPostgresRecoveryAlertPolicy): Evidence requirements, freshness, schedule-
            blocker and portable backup thresholds for recovery alerts.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ManagedPostgresRecoveryAlerts | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            id=id,
            client=client,
            body=body,
        )
    ).parsed

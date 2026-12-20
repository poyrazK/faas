from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.retention_alert_snapshot import RetentionAlertSnapshot
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    alert_id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            key=quote(str(key), safe=""),
            alert_id=quote(str(alert_id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RetentionAlertSnapshot | None:
    if response.status_code == 200:
        response_200 = RetentionAlertSnapshot.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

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
) -> Response[Problem | RetentionAlertSnapshot]:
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
    key: str,
    alert_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | RetentionAlertSnapshot]:
    """Read the saved comparison that triggered a retention regression alert in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        alert_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RetentionAlertSnapshot]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        alert_id=alert_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    alert_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | RetentionAlertSnapshot | None:
    """Read the saved comparison that triggered a retention regression alert in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        alert_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RetentionAlertSnapshot
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        alert_id=alert_id,
        client=client,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    alert_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | RetentionAlertSnapshot]:
    """Read the saved comparison that triggered a retention regression alert in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        alert_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RetentionAlertSnapshot]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        alert_id=alert_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    alert_id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | RetentionAlertSnapshot | None:
    """Read the saved comparison that triggered a retention regression alert in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        alert_id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RetentionAlertSnapshot
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            key=key,
            alert_id=alert_id,
            client=client,
        )
    ).parsed

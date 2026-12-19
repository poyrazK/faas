from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.analytics_dashboard import AnalyticsDashboard
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    dashboard: UUID,
    *,
    body: Any,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            dashboard=quote(str(dashboard), safe=""),
        ),
    }

    _kwargs["json"] = body

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AnalyticsDashboard | Problem | None:
    if response.status_code == 200:
        response_200 = AnalyticsDashboard.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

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
) -> Response[AnalyticsDashboard | Problem]:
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
    dashboard: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: Any,
) -> Response[AnalyticsDashboard | Problem]:
    """Replace the dashboard’s ordered report list or rename it in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        dashboard (UUID):
        body (Any): Replaces the dashboard's cards, renames it, or both. A rename alone may leave
            out report_keys and cards.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AnalyticsDashboard | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        dashboard=dashboard,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    dashboard: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: Any,
) -> AnalyticsDashboard | Problem | None:
    """Replace the dashboard’s ordered report list or rename it in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        dashboard (UUID):
        body (Any): Replaces the dashboard's cards, renames it, or both. A rename alone may leave
            out report_keys and cards.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AnalyticsDashboard | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        dashboard=dashboard,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    dashboard: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: Any,
) -> Response[AnalyticsDashboard | Problem]:
    """Replace the dashboard’s ordered report list or rename it in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        dashboard (UUID):
        body (Any): Replaces the dashboard's cards, renames it, or both. A rename alone may leave
            out report_keys and cards.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AnalyticsDashboard | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        dashboard=dashboard,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    dashboard: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: Any,
) -> AnalyticsDashboard | Problem | None:
    """Replace the dashboard’s ordered report list or rename it in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        dashboard (UUID):
        body (Any): Replaces the dashboard's cards, renames it, or both. A rename alone may leave
            out report_keys and cards.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AnalyticsDashboard | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            dashboard=dashboard,
            client=client,
            body=body,
        )
    ).parsed

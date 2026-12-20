from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.funnel_alert_history_page import FunnelAlertHistoryPage
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    *,
    before: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_before: str | Unset = UNSET
    if not isinstance(before, Unset):
        json_before = str(before)
    params["before"] = json_before

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            key=quote(str(key), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> FunnelAlertHistoryPage | Problem | None:
    if response.status_code == 200:
        response_200 = FunnelAlertHistoryPage.from_dict(response.json())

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
) -> Response[FunnelAlertHistoryPage | Problem]:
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
    *,
    client: AuthenticatedClient | Client,
    before: UUID | Unset = UNSET,
) -> Response[FunnelAlertHistoryPage | Problem]:
    """List a saved funnel’s regression alert transitions, most recent first in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        before (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FunnelAlertHistoryPage | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        before=before,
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
    *,
    client: AuthenticatedClient | Client,
    before: UUID | Unset = UNSET,
) -> FunnelAlertHistoryPage | Problem | None:
    """List a saved funnel’s regression alert transitions, most recent first in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        before (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FunnelAlertHistoryPage | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        client=client,
        before=before,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    before: UUID | Unset = UNSET,
) -> Response[FunnelAlertHistoryPage | Problem]:
    """List a saved funnel’s regression alert transitions, most recent first in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        before (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FunnelAlertHistoryPage | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        before=before,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
    before: UUID | Unset = UNSET,
) -> FunnelAlertHistoryPage | Problem | None:
    """List a saved funnel’s regression alert transitions, most recent first in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        before (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FunnelAlertHistoryPage | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            key=key,
            client=client,
            before=before,
        )
    ).parsed

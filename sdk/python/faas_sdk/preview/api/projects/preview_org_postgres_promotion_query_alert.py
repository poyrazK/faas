from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_promotion_query_alert_preview import PostgresPromotionQueryAlertPreview
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    *,
    since: str | Unset = UNSET,
    min_slowdown_percent: int | Unset = UNSET,
    min_added_ms_per_minute: int | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["since"] = since

    params["min_slowdown_percent"] = min_slowdown_percent

    params["min_added_ms_per_minute"] = min_added_ms_per_minute

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/postgres-query-capture/preview".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresPromotionQueryAlertPreview | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresPromotionQueryAlertPreview.from_dict(response.json())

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PostgresPromotionQueryAlertPreview | Problem]:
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
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    min_slowdown_percent: int | Unset = UNSET,
    min_added_ms_per_minute: int | Unset = UNSET,
) -> Response[PostgresPromotionQueryAlertPreview | Problem]:
    """Preview PostgreSQL regression thresholds against retained promotion comparisons (organization
    scope).

     This operation applies to the selected organization.
    Requires project environment access and account-wide PostgreSQL read access.
    Evaluates up to the newest 100 completed retained captures of the selected binding.
    Provide at least one proposed threshold. An omitted threshold inherits its baseline value.

    Args:
        organization (str):
        slug (str):
        environment (str):
        since (str | Unset):
        min_slowdown_percent (int | Unset):
        min_added_ms_per_minute (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresPromotionQueryAlertPreview | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        since=since,
        min_slowdown_percent=min_slowdown_percent,
        min_added_ms_per_minute=min_added_ms_per_minute,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    min_slowdown_percent: int | Unset = UNSET,
    min_added_ms_per_minute: int | Unset = UNSET,
) -> PostgresPromotionQueryAlertPreview | Problem | None:
    """Preview PostgreSQL regression thresholds against retained promotion comparisons (organization
    scope).

     This operation applies to the selected organization.
    Requires project environment access and account-wide PostgreSQL read access.
    Evaluates up to the newest 100 completed retained captures of the selected binding.
    Provide at least one proposed threshold. An omitted threshold inherits its baseline value.

    Args:
        organization (str):
        slug (str):
        environment (str):
        since (str | Unset):
        min_slowdown_percent (int | Unset):
        min_added_ms_per_minute (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresPromotionQueryAlertPreview | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        client=client,
        since=since,
        min_slowdown_percent=min_slowdown_percent,
        min_added_ms_per_minute=min_added_ms_per_minute,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    min_slowdown_percent: int | Unset = UNSET,
    min_added_ms_per_minute: int | Unset = UNSET,
) -> Response[PostgresPromotionQueryAlertPreview | Problem]:
    """Preview PostgreSQL regression thresholds against retained promotion comparisons (organization
    scope).

     This operation applies to the selected organization.
    Requires project environment access and account-wide PostgreSQL read access.
    Evaluates up to the newest 100 completed retained captures of the selected binding.
    Provide at least one proposed threshold. An omitted threshold inherits its baseline value.

    Args:
        organization (str):
        slug (str):
        environment (str):
        since (str | Unset):
        min_slowdown_percent (int | Unset):
        min_added_ms_per_minute (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresPromotionQueryAlertPreview | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        since=since,
        min_slowdown_percent=min_slowdown_percent,
        min_added_ms_per_minute=min_added_ms_per_minute,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    since: str | Unset = UNSET,
    min_slowdown_percent: int | Unset = UNSET,
    min_added_ms_per_minute: int | Unset = UNSET,
) -> PostgresPromotionQueryAlertPreview | Problem | None:
    """Preview PostgreSQL regression thresholds against retained promotion comparisons (organization
    scope).

     This operation applies to the selected organization.
    Requires project environment access and account-wide PostgreSQL read access.
    Evaluates up to the newest 100 completed retained captures of the selected binding.
    Provide at least one proposed threshold. An omitted threshold inherits its baseline value.

    Args:
        organization (str):
        slug (str):
        environment (str):
        since (str | Unset):
        min_slowdown_percent (int | Unset):
        min_added_ms_per_minute (int | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresPromotionQueryAlertPreview | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            client=client,
            since=since,
            min_slowdown_percent=min_slowdown_percent,
            min_added_ms_per_minute=min_added_ms_per_minute,
        )
    ).parsed

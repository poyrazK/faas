from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_promotion_verification import PostgresPromotionVerification
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    promotion: UUID,
    *,
    min_slowdown_percent: int | Unset = 30,
    min_added_ms_per_minute: int | Unset = 1000,
    explain: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["min_slowdown_percent"] = min_slowdown_percent

    params["min_added_ms_per_minute"] = min_added_ms_per_minute

    params["explain"] = explain

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-verification".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            promotion=quote(str(promotion), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresPromotionVerification | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresPromotionVerification.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PostgresPromotionVerification | Problem]:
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
    promotion: UUID,
    *,
    client: AuthenticatedClient | Client,
    min_slowdown_percent: int | Unset = 30,
    min_added_ms_per_minute: int | Unset = 1000,
    explain: bool | Unset = False,
) -> Response[PostgresPromotionVerification | Problem]:
    """Check the PostgreSQL query performance budget for an exact promotion (organization scope).

     This operation applies to the selected organization.
    Reads the retained comparison with account-wide PostgreSQL read access.
    Returns pending while evidence is being collected. Only comparable
    evidence within the supplied budget passes. Each omitted threshold
    uses its standard default independently of notification settings.

    Args:
        organization (str):
        slug (str):
        environment (str):
        promotion (UUID):
        min_slowdown_percent (int | Unset):  Default: 30.
        min_added_ms_per_minute (int | Unset):  Default: 1000.
        explain (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresPromotionVerification | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        promotion=promotion,
        min_slowdown_percent=min_slowdown_percent,
        min_added_ms_per_minute=min_added_ms_per_minute,
        explain=explain,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    promotion: UUID,
    *,
    client: AuthenticatedClient | Client,
    min_slowdown_percent: int | Unset = 30,
    min_added_ms_per_minute: int | Unset = 1000,
    explain: bool | Unset = False,
) -> PostgresPromotionVerification | Problem | None:
    """Check the PostgreSQL query performance budget for an exact promotion (organization scope).

     This operation applies to the selected organization.
    Reads the retained comparison with account-wide PostgreSQL read access.
    Returns pending while evidence is being collected. Only comparable
    evidence within the supplied budget passes. Each omitted threshold
    uses its standard default independently of notification settings.

    Args:
        organization (str):
        slug (str):
        environment (str):
        promotion (UUID):
        min_slowdown_percent (int | Unset):  Default: 30.
        min_added_ms_per_minute (int | Unset):  Default: 1000.
        explain (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresPromotionVerification | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        promotion=promotion,
        client=client,
        min_slowdown_percent=min_slowdown_percent,
        min_added_ms_per_minute=min_added_ms_per_minute,
        explain=explain,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    promotion: UUID,
    *,
    client: AuthenticatedClient | Client,
    min_slowdown_percent: int | Unset = 30,
    min_added_ms_per_minute: int | Unset = 1000,
    explain: bool | Unset = False,
) -> Response[PostgresPromotionVerification | Problem]:
    """Check the PostgreSQL query performance budget for an exact promotion (organization scope).

     This operation applies to the selected organization.
    Reads the retained comparison with account-wide PostgreSQL read access.
    Returns pending while evidence is being collected. Only comparable
    evidence within the supplied budget passes. Each omitted threshold
    uses its standard default independently of notification settings.

    Args:
        organization (str):
        slug (str):
        environment (str):
        promotion (UUID):
        min_slowdown_percent (int | Unset):  Default: 30.
        min_added_ms_per_minute (int | Unset):  Default: 1000.
        explain (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresPromotionVerification | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        promotion=promotion,
        min_slowdown_percent=min_slowdown_percent,
        min_added_ms_per_minute=min_added_ms_per_minute,
        explain=explain,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    promotion: UUID,
    *,
    client: AuthenticatedClient | Client,
    min_slowdown_percent: int | Unset = 30,
    min_added_ms_per_minute: int | Unset = 1000,
    explain: bool | Unset = False,
) -> PostgresPromotionVerification | Problem | None:
    """Check the PostgreSQL query performance budget for an exact promotion (organization scope).

     This operation applies to the selected organization.
    Reads the retained comparison with account-wide PostgreSQL read access.
    Returns pending while evidence is being collected. Only comparable
    evidence within the supplied budget passes. Each omitted threshold
    uses its standard default independently of notification settings.

    Args:
        organization (str):
        slug (str):
        environment (str):
        promotion (UUID):
        min_slowdown_percent (int | Unset):  Default: 30.
        min_added_ms_per_minute (int | Unset):  Default: 1000.
        explain (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresPromotionVerification | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            promotion=promotion,
            client=client,
            min_slowdown_percent=min_slowdown_percent,
            min_added_ms_per_minute=min_added_ms_per_minute,
            explain=explain,
        )
    ).parsed

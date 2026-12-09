from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_promotion_timeline import PostgresPromotionTimeline
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    promotion: UUID,
    *,
    by_binding: bool | Unset = False,
    saved: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["by_binding"] = by_binding

    params["saved"] = saved

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-timeline".format(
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
) -> PostgresPromotionTimeline | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresPromotionTimeline.from_dict(response.json())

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
) -> Response[PostgresPromotionTimeline | Problem]:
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
    by_binding: bool | Unset = False,
    saved: bool | Unset = False,
) -> Response[PostgresPromotionTimeline | Problem]:
    """Read the retained PostgreSQL timeline for an exact promotion (organization scope).

     This operation applies to the selected organization.
    Requires project environment access and account-wide PostgreSQL read access.
    The timeline aligns saved query comparison windows with promotion events and
    retained database compute starts. SQLSTATE counts include retained events
    only. Timing overlap is an investigation lead.

    Args:
        organization (str):
        slug (str):
        environment (str):
        promotion (UUID):
        by_binding (bool | Unset):  Default: False.
        saved (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresPromotionTimeline | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        promotion=promotion,
        by_binding=by_binding,
        saved=saved,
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
    by_binding: bool | Unset = False,
    saved: bool | Unset = False,
) -> PostgresPromotionTimeline | Problem | None:
    """Read the retained PostgreSQL timeline for an exact promotion (organization scope).

     This operation applies to the selected organization.
    Requires project environment access and account-wide PostgreSQL read access.
    The timeline aligns saved query comparison windows with promotion events and
    retained database compute starts. SQLSTATE counts include retained events
    only. Timing overlap is an investigation lead.

    Args:
        organization (str):
        slug (str):
        environment (str):
        promotion (UUID):
        by_binding (bool | Unset):  Default: False.
        saved (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresPromotionTimeline | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        promotion=promotion,
        client=client,
        by_binding=by_binding,
        saved=saved,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    promotion: UUID,
    *,
    client: AuthenticatedClient | Client,
    by_binding: bool | Unset = False,
    saved: bool | Unset = False,
) -> Response[PostgresPromotionTimeline | Problem]:
    """Read the retained PostgreSQL timeline for an exact promotion (organization scope).

     This operation applies to the selected organization.
    Requires project environment access and account-wide PostgreSQL read access.
    The timeline aligns saved query comparison windows with promotion events and
    retained database compute starts. SQLSTATE counts include retained events
    only. Timing overlap is an investigation lead.

    Args:
        organization (str):
        slug (str):
        environment (str):
        promotion (UUID):
        by_binding (bool | Unset):  Default: False.
        saved (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresPromotionTimeline | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        promotion=promotion,
        by_binding=by_binding,
        saved=saved,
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
    by_binding: bool | Unset = False,
    saved: bool | Unset = False,
) -> PostgresPromotionTimeline | Problem | None:
    """Read the retained PostgreSQL timeline for an exact promotion (organization scope).

     This operation applies to the selected organization.
    Requires project environment access and account-wide PostgreSQL read access.
    The timeline aligns saved query comparison windows with promotion events and
    retained database compute starts. SQLSTATE counts include retained events
    only. Timing overlap is an investigation lead.

    Args:
        organization (str):
        slug (str):
        environment (str):
        promotion (UUID):
        by_binding (bool | Unset):  Default: False.
        saved (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresPromotionTimeline | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            promotion=promotion,
            client=client,
            by_binding=by_binding,
            saved=saved,
        )
    ).parsed

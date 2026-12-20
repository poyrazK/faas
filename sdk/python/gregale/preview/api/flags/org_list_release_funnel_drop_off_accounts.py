from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.insight_funnel_accounts_page import InsightFunnelAccountsPage
from ...models.problem import Problem
from ...models.release_funnel_drop_off_accounts_request import ReleaseFunnelDropOffAccountsRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    *,
    body: ReleaseFunnelDropOffAccountsRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            review=quote(str(review), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> InsightFunnelAccountsPage | Problem | None:
    if response.status_code == 200:
        response_200 = InsightFunnelAccountsPage.from_dict(response.json())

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
) -> Response[InsightFunnelAccountsPage | Problem]:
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
    review: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseFunnelDropOffAccountsRequest,
) -> Response[InsightFunnelAccountsPage | Problem]:
    """List accounts in one drop-off path from a release review in a company project.

     Uses the same captured entry period and conversion windows as the comparison (POST
    /insights/release-reviews/{review}/funnel/drop-off/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        body (ReleaseFunnelDropOffAccountsRequest): Release funnel drop off accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightFunnelAccountsPage | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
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
    review: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseFunnelDropOffAccountsRequest,
) -> InsightFunnelAccountsPage | Problem | None:
    """List accounts in one drop-off path from a release review in a company project.

     Uses the same captured entry period and conversion windows as the comparison (POST
    /insights/release-reviews/{review}/funnel/drop-off/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        body (ReleaseFunnelDropOffAccountsRequest): Release funnel drop off accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightFunnelAccountsPage | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseFunnelDropOffAccountsRequest,
) -> Response[InsightFunnelAccountsPage | Problem]:
    """List accounts in one drop-off path from a release review in a company project.

     Uses the same captured entry period and conversion windows as the comparison (POST
    /insights/release-reviews/{review}/funnel/drop-off/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        body (ReleaseFunnelDropOffAccountsRequest): Release funnel drop off accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightFunnelAccountsPage | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ReleaseFunnelDropOffAccountsRequest,
) -> InsightFunnelAccountsPage | Problem | None:
    """List accounts in one drop-off path from a release review in a company project.

     Uses the same captured entry period and conversion windows as the comparison (POST
    /insights/release-reviews/{review}/funnel/drop-off/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        body (ReleaseFunnelDropOffAccountsRequest): Release funnel drop off accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightFunnelAccountsPage | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            review=review,
            client=client,
            body=body,
        )
    ).parsed

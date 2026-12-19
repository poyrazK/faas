from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.insight_retention_accounts_page import InsightRetentionAccountsPage
from ...models.problem import Problem
from ...models.retention_release_accounts_request import RetentionReleaseAccountsRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    *,
    body: RetentionReleaseAccountsRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts".format(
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
) -> InsightRetentionAccountsPage | Problem | None:
    if response.status_code == 200:
        response_200 = InsightRetentionAccountsPage.from_dict(response.json())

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
) -> Response[InsightRetentionAccountsPage | Problem]:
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
    body: RetentionReleaseAccountsRequest,
) -> Response[InsightRetentionAccountsPage | Problem]:
    """List returned or missed accounts for a saved retention review variant in a company project.

     Uses the review's saved cohort enrollment window, flag attribution and observation cutoff. Account
    details use events still available in the project environment (POST /insights/release-
    reviews/{review}/retention/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        body (RetentionReleaseAccountsRequest): Retention release accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightRetentionAccountsPage | Problem]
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
    body: RetentionReleaseAccountsRequest,
) -> InsightRetentionAccountsPage | Problem | None:
    """List returned or missed accounts for a saved retention review variant in a company project.

     Uses the review's saved cohort enrollment window, flag attribution and observation cutoff. Account
    details use events still available in the project environment (POST /insights/release-
    reviews/{review}/retention/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        body (RetentionReleaseAccountsRequest): Retention release accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightRetentionAccountsPage | Problem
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
    body: RetentionReleaseAccountsRequest,
) -> Response[InsightRetentionAccountsPage | Problem]:
    """List returned or missed accounts for a saved retention review variant in a company project.

     Uses the review's saved cohort enrollment window, flag attribution and observation cutoff. Account
    details use events still available in the project environment (POST /insights/release-
    reviews/{review}/retention/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        body (RetentionReleaseAccountsRequest): Retention release accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightRetentionAccountsPage | Problem]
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
    body: RetentionReleaseAccountsRequest,
) -> InsightRetentionAccountsPage | Problem | None:
    """List returned or missed accounts for a saved retention review variant in a company project.

     Uses the review's saved cohort enrollment window, flag attribution and observation cutoff. Account
    details use events still available in the project environment (POST /insights/release-
    reviews/{review}/retention/accounts in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        body (RetentionReleaseAccountsRequest): Retention release accounts request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightRetentionAccountsPage | Problem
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

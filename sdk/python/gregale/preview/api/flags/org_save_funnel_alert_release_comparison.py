from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.analytics_release_review import AnalyticsReleaseReview
from ...models.problem import Problem
from ...models.save_funnel_release_comparison_request import SaveFunnelReleaseComparisonRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    alert_id: UUID,
    activation: UUID,
    *,
    body: SaveFunnelReleaseComparisonRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            key=quote(str(key), safe=""),
            alert_id=quote(str(alert_id), safe=""),
            activation=quote(str(activation), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AnalyticsReleaseReview | Problem | None:
    if response.status_code == 200:
        response_200 = AnalyticsReleaseReview.from_dict(response.json())

        return response_200

    if response.status_code == 201:
        response_201 = AnalyticsReleaseReview.from_dict(response.json())

        return response_201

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
) -> Response[AnalyticsReleaseReview | Problem]:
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
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SaveFunnelReleaseComparisonRequest,
) -> Response[AnalyticsReleaseReview | Problem]:
    """Save the displayed funnel release comparison to Release reviews in a company project.

     Stores the signed comparison exactly as shown. Submitting the same capture returns the existing
    review (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a
    company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        alert_id (UUID):
        activation (UUID):
        body (SaveFunnelReleaseComparisonRequest): Save funnel release comparison request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AnalyticsReleaseReview | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        alert_id=alert_id,
        activation=activation,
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
    key: str,
    alert_id: UUID,
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SaveFunnelReleaseComparisonRequest,
) -> AnalyticsReleaseReview | Problem | None:
    """Save the displayed funnel release comparison to Release reviews in a company project.

     Stores the signed comparison exactly as shown. Submitting the same capture returns the existing
    review (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a
    company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        alert_id (UUID):
        activation (UUID):
        body (SaveFunnelReleaseComparisonRequest): Save funnel release comparison request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AnalyticsReleaseReview | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        alert_id=alert_id,
        activation=activation,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    alert_id: UUID,
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SaveFunnelReleaseComparisonRequest,
) -> Response[AnalyticsReleaseReview | Problem]:
    """Save the displayed funnel release comparison to Release reviews in a company project.

     Stores the signed comparison exactly as shown. Submitting the same capture returns the existing
    review (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a
    company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        alert_id (UUID):
        activation (UUID):
        body (SaveFunnelReleaseComparisonRequest): Save funnel release comparison request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AnalyticsReleaseReview | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        alert_id=alert_id,
        activation=activation,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    alert_id: UUID,
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: SaveFunnelReleaseComparisonRequest,
) -> AnalyticsReleaseReview | Problem | None:
    """Save the displayed funnel release comparison to Release reviews in a company project.

     Stores the signed comparison exactly as shown. Submitting the same capture returns the existing
    review (POST /insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation} in a
    company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        alert_id (UUID):
        activation (UUID):
        body (SaveFunnelReleaseComparisonRequest): Save funnel release comparison request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AnalyticsReleaseReview | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            key=key,
            alert_id=alert_id,
            activation=activation,
            client=client,
            body=body,
        )
    ).parsed

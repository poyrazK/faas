from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.analytics_release_review import AnalyticsReleaseReview
from ...models.analytics_release_review_request import AnalyticsReleaseReviewRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    *,
    body: AnalyticsReleaseReviewRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AnalyticsReleaseReview | Problem | None:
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
    *,
    client: AuthenticatedClient | Client,
    body: AnalyticsReleaseReviewRequest,
) -> Response[AnalyticsReleaseReview | Problem]:
    """Capture a saved funnel or week-one account retention for a flag rollout in a company project.

     Requires deploy-write access and MFA when configured. Funnel reviews use the current flag
    publication and request telemetry. Retention reviews can use older publications and attribute
    accounts to the flag recorded on their first event. Week-one return windows close as of the capture
    time (POST /insights/release-reviews in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (AnalyticsReleaseReviewRequest): Analytics release review request.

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
    *,
    client: AuthenticatedClient | Client,
    body: AnalyticsReleaseReviewRequest,
) -> AnalyticsReleaseReview | Problem | None:
    """Capture a saved funnel or week-one account retention for a flag rollout in a company project.

     Requires deploy-write access and MFA when configured. Funnel reviews use the current flag
    publication and request telemetry. Retention reviews can use older publications and attribute
    accounts to the flag recorded on their first event. Week-one return windows close as of the capture
    time (POST /insights/release-reviews in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (AnalyticsReleaseReviewRequest): Analytics release review request.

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
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: AnalyticsReleaseReviewRequest,
) -> Response[AnalyticsReleaseReview | Problem]:
    """Capture a saved funnel or week-one account retention for a flag rollout in a company project.

     Requires deploy-write access and MFA when configured. Funnel reviews use the current flag
    publication and request telemetry. Retention reviews can use older publications and attribute
    accounts to the flag recorded on their first event. Week-one return windows close as of the capture
    time (POST /insights/release-reviews in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (AnalyticsReleaseReviewRequest): Analytics release review request.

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
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    body: AnalyticsReleaseReviewRequest,
) -> AnalyticsReleaseReview | Problem | None:
    """Capture a saved funnel or week-one account retention for a flag rollout in a company project.

     Requires deploy-write access and MFA when configured. Funnel reviews use the current flag
    publication and request telemetry. Retention reviews can use older publications and attribute
    accounts to the flag recorded on their first event. Week-one return windows close as of the capture
    time (POST /insights/release-reviews in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        body (AnalyticsReleaseReviewRequest): Analytics release review request.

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
            client=client,
            body=body,
        )
    ).parsed

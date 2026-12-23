from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.create_release_recovery_validation_request import CreateReleaseRecoveryValidationRequest
from ...models.funnel_release_comparison_pending import FunnelReleaseComparisonPending
from ...models.problem import Problem
from ...models.release_recovery_validation import ReleaseRecoveryValidation
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    body: CreateReleaseRecoveryValidationRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            review=quote(str(review), safe=""),
            recovery=quote(str(recovery), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation | None:
    if response.status_code == 200:
        response_200 = ReleaseRecoveryValidation.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = FunnelReleaseComparisonPending.from_dict(response.json())

        return response_202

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
) -> Response[FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation]:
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
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CreateReleaseRecoveryValidationRequest,
) -> Response[FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation]:
    """Save a comparison of the original drop-off path around the selected fix in a company project.

     Compares the configured number of full entry days on each side of the fix, after both conversion
    windows close. Excludes the fixed recovery cohort. Returns the same saved result for repeated
    requests for that fix (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a
    company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        body (CreateReleaseRecoveryValidationRequest): Create release recovery validation request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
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
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CreateReleaseRecoveryValidationRequest,
) -> FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation | None:
    """Save a comparison of the original drop-off path around the selected fix in a company project.

     Compares the configured number of full entry days on each side of the fix, after both conversion
    windows close. Excludes the fixed recovery cohort. Returns the same saved result for repeated
    requests for that fix (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a
    company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        body (CreateReleaseRecoveryValidationRequest): Create release recovery validation request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CreateReleaseRecoveryValidationRequest,
) -> Response[FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation]:
    """Save a comparison of the original drop-off path around the selected fix in a company project.

     Compares the configured number of full entry days on each side of the fix, after both conversion
    windows close. Excludes the fixed recovery cohort. Returns the same saved result for repeated
    requests for that fix (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a
    company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        body (CreateReleaseRecoveryValidationRequest): Create release recovery validation request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: CreateReleaseRecoveryValidationRequest,
) -> FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation | None:
    """Save a comparison of the original drop-off path around the selected fix in a company project.

     Compares the configured number of full entry days on each side of the fix, after both conversion
    windows close. Excludes the fixed recovery cohort. Returns the same saved result for repeated
    requests for that fix (POST /insights/release-reviews/{review}/recoveries/{recovery}/validation in a
    company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        body (CreateReleaseRecoveryValidationRequest): Create release recovery validation request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FunnelReleaseComparisonPending | Problem | ReleaseRecoveryValidation
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            review=review,
            recovery=recovery,
            client=client,
            body=body,
        )
    ).parsed

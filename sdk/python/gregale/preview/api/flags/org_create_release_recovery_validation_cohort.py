from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.create_release_recovery_validation_cohort_request import CreateReleaseRecoveryValidationCohortRequest
from ...models.insight_saved_account_cohort import InsightSavedAccountCohort
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    body: CreateReleaseRecoveryValidationCohortRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort".format(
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
) -> InsightSavedAccountCohort | Problem | None:
    if response.status_code == 201:
        response_201 = InsightSavedAccountCohort.from_dict(response.json())

        return response_201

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
) -> Response[InsightSavedAccountCohort | Problem]:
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
    body: CreateReleaseRecoveryValidationCohortRequest,
) -> Response[InsightSavedAccountCohort | Problem]:
    """Save the post-fix affected accounts in a segment as a cohort in a company project.

     Captures the full matching group after checking that retained events reproduce the saved count. The
    snapshot records its source comparison and can be used in Retention (POST /insights/release-
    reviews/{review}/recoveries/{recovery}/validation/accounts/cohort in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        body (CreateReleaseRecoveryValidationCohortRequest): Create release recovery validation
            cohort request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightSavedAccountCohort | Problem]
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
    body: CreateReleaseRecoveryValidationCohortRequest,
) -> InsightSavedAccountCohort | Problem | None:
    """Save the post-fix affected accounts in a segment as a cohort in a company project.

     Captures the full matching group after checking that retained events reproduce the saved count. The
    snapshot records its source comparison and can be used in Retention (POST /insights/release-
    reviews/{review}/recoveries/{recovery}/validation/accounts/cohort in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        body (CreateReleaseRecoveryValidationCohortRequest): Create release recovery validation
            cohort request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightSavedAccountCohort | Problem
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
    body: CreateReleaseRecoveryValidationCohortRequest,
) -> Response[InsightSavedAccountCohort | Problem]:
    """Save the post-fix affected accounts in a segment as a cohort in a company project.

     Captures the full matching group after checking that retained events reproduce the saved count. The
    snapshot records its source comparison and can be used in Retention (POST /insights/release-
    reviews/{review}/recoveries/{recovery}/validation/accounts/cohort in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        body (CreateReleaseRecoveryValidationCohortRequest): Create release recovery validation
            cohort request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[InsightSavedAccountCohort | Problem]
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
    body: CreateReleaseRecoveryValidationCohortRequest,
) -> InsightSavedAccountCohort | Problem | None:
    """Save the post-fix affected accounts in a segment as a cohort in a company project.

     Captures the full matching group after checking that retained events reproduce the saved count. The
    snapshot records its source comparison and can be used in Retention (POST /insights/release-
    reviews/{review}/recoveries/{recovery}/validation/accounts/cohort in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        body (CreateReleaseRecoveryValidationCohortRequest): Create release recovery validation
            cohort request.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        InsightSavedAccountCohort | Problem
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

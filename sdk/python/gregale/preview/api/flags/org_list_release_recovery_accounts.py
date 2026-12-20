import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.org_list_release_recovery_accounts_outcome import (
    OrgListReleaseRecoveryAccountsOutcome,
)
from ...models.problem import Problem
from ...models.release_recovery_accounts_page import ReleaseRecoveryAccountsPage
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    activation_id: UUID,
    observed_until: datetime.datetime,
    outcome: OrgListReleaseRecoveryAccountsOutcome,
    after: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_activation_id = str(activation_id)
    params["activation_id"] = json_activation_id

    json_observed_until = observed_until.isoformat()
    params["observed_until"] = json_observed_until

    json_outcome: str = outcome
    params["outcome"] = json_outcome

    json_after: str | Unset = UNSET
    if not isinstance(after, Unset):
        json_after = str(after)
    params["after"] = json_after

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            review=quote(str(review), safe=""),
            recovery=quote(str(recovery), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseRecoveryAccountsPage | None:
    if response.status_code == 200:
        response_200 = ReleaseRecoveryAccountsPage.from_dict(response.json())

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
) -> Response[Problem | ReleaseRecoveryAccountsPage]:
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
    activation_id: UUID,
    observed_until: datetime.datetime,
    outcome: OrgListReleaseRecoveryAccountsOutcome,
    after: UUID | Unset = UNSET,
) -> Response[Problem | ReleaseRecoveryAccountsPage]:
    """List accounts for one outcome of a saved release recovery report in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        activation_id (UUID):
        observed_until (datetime.datetime):
        outcome (OrgListReleaseRecoveryAccountsOutcome):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseRecoveryAccountsPage]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
        activation_id=activation_id,
        observed_until=observed_until,
        outcome=outcome,
        after=after,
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
    activation_id: UUID,
    observed_until: datetime.datetime,
    outcome: OrgListReleaseRecoveryAccountsOutcome,
    after: UUID | Unset = UNSET,
) -> Problem | ReleaseRecoveryAccountsPage | None:
    """List accounts for one outcome of a saved release recovery report in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        activation_id (UUID):
        observed_until (datetime.datetime):
        outcome (OrgListReleaseRecoveryAccountsOutcome):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseRecoveryAccountsPage
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
        client=client,
        activation_id=activation_id,
        observed_until=observed_until,
        outcome=outcome,
        after=after,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    review: UUID,
    recovery: UUID,
    *,
    client: AuthenticatedClient | Client,
    activation_id: UUID,
    observed_until: datetime.datetime,
    outcome: OrgListReleaseRecoveryAccountsOutcome,
    after: UUID | Unset = UNSET,
) -> Response[Problem | ReleaseRecoveryAccountsPage]:
    """List accounts for one outcome of a saved release recovery report in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        activation_id (UUID):
        observed_until (datetime.datetime):
        outcome (OrgListReleaseRecoveryAccountsOutcome):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseRecoveryAccountsPage]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        review=review,
        recovery=recovery,
        activation_id=activation_id,
        observed_until=observed_until,
        outcome=outcome,
        after=after,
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
    activation_id: UUID,
    observed_until: datetime.datetime,
    outcome: OrgListReleaseRecoveryAccountsOutcome,
    after: UUID | Unset = UNSET,
) -> Problem | ReleaseRecoveryAccountsPage | None:
    """List accounts for one outcome of a saved release recovery report in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        review (UUID):
        recovery (UUID):
        activation_id (UUID):
        observed_until (datetime.datetime):
        outcome (OrgListReleaseRecoveryAccountsOutcome):
        after (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseRecoveryAccountsPage
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            review=review,
            recovery=recovery,
            client=client,
            activation_id=activation_id,
            observed_until=observed_until,
            outcome=outcome,
            after=after,
        )
    ).parsed

from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.funnel_release_comparison_pending import FunnelReleaseComparisonPending
from ...models.problem import Problem
from ...models.saved_funnel_release_comparison_preview import SavedFunnelReleaseComparisonPreview
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    activation: UUID,
    *,
    segment_property: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["segment_property"] = segment_property

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            key=quote(str(key), safe=""),
            activation=quote(str(activation), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview | None:
    if response.status_code == 200:
        response_200 = SavedFunnelReleaseComparisonPreview.from_dict(response.json())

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
) -> Response[FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview]:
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
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    segment_property: str | Unset = UNSET,
) -> Response[FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview]:
    """Compare the saved funnel before and after a release in the environment in a company project.

     Uses equal entry periods with full conversion windows, the saved steps and primary cohort, and an
    optional entry property. Reports the latest other release within the observation interval (GET
    /insights/saved/{key}/release-comparison/{activation} in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        activation (UUID):
        segment_property (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        activation=activation,
        segment_property=segment_property,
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
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    segment_property: str | Unset = UNSET,
) -> FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview | None:
    """Compare the saved funnel before and after a release in the environment in a company project.

     Uses equal entry periods with full conversion windows, the saved steps and primary cohort, and an
    optional entry property. Reports the latest other release within the observation interval (GET
    /insights/saved/{key}/release-comparison/{activation} in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        activation (UUID):
        segment_property (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        activation=activation,
        client=client,
        segment_property=segment_property,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    segment_property: str | Unset = UNSET,
) -> Response[FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview]:
    """Compare the saved funnel before and after a release in the environment in a company project.

     Uses equal entry periods with full conversion windows, the saved steps and primary cohort, and an
    optional entry property. Reports the latest other release within the observation interval (GET
    /insights/saved/{key}/release-comparison/{activation} in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        activation (UUID):
        segment_property (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        activation=activation,
        segment_property=segment_property,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    segment_property: str | Unset = UNSET,
) -> FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview | None:
    """Compare the saved funnel before and after a release in the environment in a company project.

     Uses equal entry periods with full conversion windows, the saved steps and primary cohort, and an
    optional entry property. Reports the latest other release within the observation interval (GET
    /insights/saved/{key}/release-comparison/{activation} in a company project).

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        activation (UUID):
        segment_property (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FunnelReleaseComparisonPending | Problem | SavedFunnelReleaseComparisonPreview
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            key=key,
            activation=activation,
            client=client,
            segment_property=segment_property,
        )
    ).parsed

from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.funnel_deployment_comparison_preview import FunnelDeploymentComparisonPreview
from ...models.funnel_release_comparison_pending import FunnelReleaseComparisonPending
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    change: UUID,
    *,
    segment_property: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["segment_property"] = segment_property

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            key=quote(str(key), safe=""),
            change=quote(str(change), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem | None:
    if response.status_code == 200:
        response_200 = FunnelDeploymentComparisonPreview.from_dict(response.json())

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
) -> Response[FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem]:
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
    change: UUID,
    *,
    client: AuthenticatedClient | Client,
    segment_property: str | Unset = UNSET,
) -> Response[FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem]:
    """Compare the saved funnel before and after a deploy in a company project.

     Uses equal entry periods with full conversion windows. After a canary, entrants from the shared-
    traffic period count on neither side. Names other deploys in the project, and the latest project
    release, within the observed periods, because either could explain a change in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        change (UUID):
        segment_property (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        change=change,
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
    change: UUID,
    *,
    client: AuthenticatedClient | Client,
    segment_property: str | Unset = UNSET,
) -> FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem | None:
    """Compare the saved funnel before and after a deploy in a company project.

     Uses equal entry periods with full conversion windows. After a canary, entrants from the shared-
    traffic period count on neither side. Names other deploys in the project, and the latest project
    release, within the observed periods, because either could explain a change in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        change (UUID):
        segment_property (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        change=change,
        client=client,
        segment_property=segment_property,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    change: UUID,
    *,
    client: AuthenticatedClient | Client,
    segment_property: str | Unset = UNSET,
) -> Response[FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem]:
    """Compare the saved funnel before and after a deploy in a company project.

     Uses equal entry periods with full conversion windows. After a canary, entrants from the shared-
    traffic period count on neither side. Names other deploys in the project, and the latest project
    release, within the observed periods, because either could explain a change in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        change (UUID):
        segment_property (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        key=key,
        change=change,
        segment_property=segment_property,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    key: str,
    change: UUID,
    *,
    client: AuthenticatedClient | Client,
    segment_property: str | Unset = UNSET,
) -> FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem | None:
    """Compare the saved funnel before and after a deploy in a company project.

     Uses equal entry periods with full conversion windows. After a canary, entrants from the shared-
    traffic period count on neither side. Names other deploys in the project, and the latest project
    release, within the observed periods, because either could explain a change in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        key (str):
        change (UUID):
        segment_property (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FunnelDeploymentComparisonPreview | FunnelReleaseComparisonPending | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            key=key,
            change=change,
            client=client,
            segment_property=segment_property,
        )
    ).parsed

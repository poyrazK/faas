import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_release_activation_diff import ProjectReleaseActivationDiff
from ...models.project_release_change_kind import ProjectReleaseChangeKind
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    activation: UUID,
    *,
    against_activation: UUID | Unset = UNSET,
    intervening_before: str | Unset = UNSET,
    impact: bool | Unset = UNSET,
    impact_timeline: bool | Unset = UNSET,
    flag_before: int | Unset = UNSET,
    gateway_before: str | Unset = UNSET,
    config_before: int | Unset = UNSET,
    sealed_before: str | Unset = UNSET,
    change_timeline: bool | Unset = UNSET,
    since_activation: bool | Unset = UNSET,
    change_through: datetime.datetime | Unset = UNSET,
    change_kind: ProjectReleaseChangeKind | Unset = UNSET,
    change_before: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_against_activation: str | Unset = UNSET
    if not isinstance(against_activation, Unset):
        json_against_activation = str(against_activation)
    params["against_activation"] = json_against_activation

    params["intervening_before"] = intervening_before

    params["impact"] = impact

    params["impact_timeline"] = impact_timeline

    params["flag_before"] = flag_before

    params["gateway_before"] = gateway_before

    params["config_before"] = config_before

    params["sealed_before"] = sealed_before

    params["change_timeline"] = change_timeline

    params["since_activation"] = since_activation

    json_change_through: str | Unset = UNSET
    if not isinstance(change_through, Unset):
        json_change_through = change_through.isoformat()
    params["change_through"] = json_change_through

    json_change_kind: str | Unset = UNSET
    if not isinstance(change_kind, Unset):
        json_change_kind = change_kind

    params["change_kind"] = json_change_kind

    params["change_before"] = change_before

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/release-sets/activations/{activation}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            activation=quote(str(activation), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectReleaseActivationDiff | None:
    if response.status_code == 200:
        response_200 = ProjectReleaseActivationDiff.from_dict(response.json())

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProjectReleaseActivationDiff]:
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
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    against_activation: UUID | Unset = UNSET,
    intervening_before: str | Unset = UNSET,
    impact: bool | Unset = UNSET,
    impact_timeline: bool | Unset = UNSET,
    flag_before: int | Unset = UNSET,
    gateway_before: str | Unset = UNSET,
    config_before: int | Unset = UNSET,
    sealed_before: str | Unset = UNSET,
    change_timeline: bool | Unset = UNSET,
    since_activation: bool | Unset = UNSET,
    change_through: datetime.datetime | Unset = UNSET,
    change_kind: ProjectReleaseChangeKind | Unset = UNSET,
    change_before: str | Unset = UNSET,
) -> Response[Problem | ProjectReleaseActivationDiff]:
    """Compare workload membership for a recorded organization project activation.

     Supply against_activation to compare the two resulting workload graphs and list events between them.
    Older receipts may cover only part of the membership.

    Args:
        organization (str):
        slug (str):
        environment (str):
        activation (UUID):
        against_activation (UUID | Unset):
        intervening_before (str | Unset):
        impact (bool | Unset):
        impact_timeline (bool | Unset):
        flag_before (int | Unset):
        gateway_before (str | Unset):
        config_before (int | Unset):
        sealed_before (str | Unset):
        change_timeline (bool | Unset):
        since_activation (bool | Unset):
        change_through (datetime.datetime | Unset):
        change_kind (ProjectReleaseChangeKind | Unset): The source category of an event in the
            unified project release timeline.
        change_before (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectReleaseActivationDiff]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        activation=activation,
        against_activation=against_activation,
        intervening_before=intervening_before,
        impact=impact,
        impact_timeline=impact_timeline,
        flag_before=flag_before,
        gateway_before=gateway_before,
        config_before=config_before,
        sealed_before=sealed_before,
        change_timeline=change_timeline,
        since_activation=since_activation,
        change_through=change_through,
        change_kind=change_kind,
        change_before=change_before,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    against_activation: UUID | Unset = UNSET,
    intervening_before: str | Unset = UNSET,
    impact: bool | Unset = UNSET,
    impact_timeline: bool | Unset = UNSET,
    flag_before: int | Unset = UNSET,
    gateway_before: str | Unset = UNSET,
    config_before: int | Unset = UNSET,
    sealed_before: str | Unset = UNSET,
    change_timeline: bool | Unset = UNSET,
    since_activation: bool | Unset = UNSET,
    change_through: datetime.datetime | Unset = UNSET,
    change_kind: ProjectReleaseChangeKind | Unset = UNSET,
    change_before: str | Unset = UNSET,
) -> Problem | ProjectReleaseActivationDiff | None:
    """Compare workload membership for a recorded organization project activation.

     Supply against_activation to compare the two resulting workload graphs and list events between them.
    Older receipts may cover only part of the membership.

    Args:
        organization (str):
        slug (str):
        environment (str):
        activation (UUID):
        against_activation (UUID | Unset):
        intervening_before (str | Unset):
        impact (bool | Unset):
        impact_timeline (bool | Unset):
        flag_before (int | Unset):
        gateway_before (str | Unset):
        config_before (int | Unset):
        sealed_before (str | Unset):
        change_timeline (bool | Unset):
        since_activation (bool | Unset):
        change_through (datetime.datetime | Unset):
        change_kind (ProjectReleaseChangeKind | Unset): The source category of an event in the
            unified project release timeline.
        change_before (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectReleaseActivationDiff
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        activation=activation,
        client=client,
        against_activation=against_activation,
        intervening_before=intervening_before,
        impact=impact,
        impact_timeline=impact_timeline,
        flag_before=flag_before,
        gateway_before=gateway_before,
        config_before=config_before,
        sealed_before=sealed_before,
        change_timeline=change_timeline,
        since_activation=since_activation,
        change_through=change_through,
        change_kind=change_kind,
        change_before=change_before,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    against_activation: UUID | Unset = UNSET,
    intervening_before: str | Unset = UNSET,
    impact: bool | Unset = UNSET,
    impact_timeline: bool | Unset = UNSET,
    flag_before: int | Unset = UNSET,
    gateway_before: str | Unset = UNSET,
    config_before: int | Unset = UNSET,
    sealed_before: str | Unset = UNSET,
    change_timeline: bool | Unset = UNSET,
    since_activation: bool | Unset = UNSET,
    change_through: datetime.datetime | Unset = UNSET,
    change_kind: ProjectReleaseChangeKind | Unset = UNSET,
    change_before: str | Unset = UNSET,
) -> Response[Problem | ProjectReleaseActivationDiff]:
    """Compare workload membership for a recorded organization project activation.

     Supply against_activation to compare the two resulting workload graphs and list events between them.
    Older receipts may cover only part of the membership.

    Args:
        organization (str):
        slug (str):
        environment (str):
        activation (UUID):
        against_activation (UUID | Unset):
        intervening_before (str | Unset):
        impact (bool | Unset):
        impact_timeline (bool | Unset):
        flag_before (int | Unset):
        gateway_before (str | Unset):
        config_before (int | Unset):
        sealed_before (str | Unset):
        change_timeline (bool | Unset):
        since_activation (bool | Unset):
        change_through (datetime.datetime | Unset):
        change_kind (ProjectReleaseChangeKind | Unset): The source category of an event in the
            unified project release timeline.
        change_before (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectReleaseActivationDiff]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        activation=activation,
        against_activation=against_activation,
        intervening_before=intervening_before,
        impact=impact,
        impact_timeline=impact_timeline,
        flag_before=flag_before,
        gateway_before=gateway_before,
        config_before=config_before,
        sealed_before=sealed_before,
        change_timeline=change_timeline,
        since_activation=since_activation,
        change_through=change_through,
        change_kind=change_kind,
        change_before=change_before,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    activation: UUID,
    *,
    client: AuthenticatedClient | Client,
    against_activation: UUID | Unset = UNSET,
    intervening_before: str | Unset = UNSET,
    impact: bool | Unset = UNSET,
    impact_timeline: bool | Unset = UNSET,
    flag_before: int | Unset = UNSET,
    gateway_before: str | Unset = UNSET,
    config_before: int | Unset = UNSET,
    sealed_before: str | Unset = UNSET,
    change_timeline: bool | Unset = UNSET,
    since_activation: bool | Unset = UNSET,
    change_through: datetime.datetime | Unset = UNSET,
    change_kind: ProjectReleaseChangeKind | Unset = UNSET,
    change_before: str | Unset = UNSET,
) -> Problem | ProjectReleaseActivationDiff | None:
    """Compare workload membership for a recorded organization project activation.

     Supply against_activation to compare the two resulting workload graphs and list events between them.
    Older receipts may cover only part of the membership.

    Args:
        organization (str):
        slug (str):
        environment (str):
        activation (UUID):
        against_activation (UUID | Unset):
        intervening_before (str | Unset):
        impact (bool | Unset):
        impact_timeline (bool | Unset):
        flag_before (int | Unset):
        gateway_before (str | Unset):
        config_before (int | Unset):
        sealed_before (str | Unset):
        change_timeline (bool | Unset):
        since_activation (bool | Unset):
        change_through (datetime.datetime | Unset):
        change_kind (ProjectReleaseChangeKind | Unset): The source category of an event in the
            unified project release timeline.
        change_before (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectReleaseActivationDiff
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            activation=activation,
            client=client,
            against_activation=against_activation,
            intervening_before=intervening_before,
            impact=impact,
            impact_timeline=impact_timeline,
            flag_before=flag_before,
            gateway_before=gateway_before,
            config_before=config_before,
            sealed_before=sealed_before,
            change_timeline=change_timeline,
            since_activation=since_activation,
            change_through=change_through,
            change_kind=change_kind,
            change_before=change_before,
        )
    ).parsed

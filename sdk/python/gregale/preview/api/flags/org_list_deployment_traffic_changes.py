from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.deployment_traffic_change_list import DeploymentTrafficChangeList
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    *,
    app: str | Unset = UNSET,
    deployment: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["app"] = app

    json_deployment: str | Unset = UNSET
    if not isinstance(deployment, Unset):
        json_deployment = str(deployment)
    params["deployment"] = json_deployment

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/deployment-changes".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DeploymentTrafficChangeList | Problem | None:
    if response.status_code == 200:
        response_200 = DeploymentTrafficChangeList.from_dict(response.json())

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
) -> Response[DeploymentTrafficChangeList | Problem]:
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
    app: str | Unset = UNSET,
    deployment: UUID | Unset = UNSET,
) -> Response[DeploymentTrafficChangeList | Problem]:
    """List recent deploys in the environment that a saved funnel can be compared around in a company
    project.

     The newest 50 deploys within the plan's event retention. Each entry is the moment one deployment of
    an app took all traffic from a different one, so an app's first deploy and a canary that was given
    up are absent. Requires the funnel_deployment_comparison platform flag in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        app (str | Unset):
        deployment (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentTrafficChangeList | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        app=app,
        deployment=deployment,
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
    app: str | Unset = UNSET,
    deployment: UUID | Unset = UNSET,
) -> DeploymentTrafficChangeList | Problem | None:
    """List recent deploys in the environment that a saved funnel can be compared around in a company
    project.

     The newest 50 deploys within the plan's event retention. Each entry is the moment one deployment of
    an app took all traffic from a different one, so an app's first deploy and a canary that was given
    up are absent. Requires the funnel_deployment_comparison platform flag in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        app (str | Unset):
        deployment (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentTrafficChangeList | Problem
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        client=client,
        app=app,
        deployment=deployment,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    deployment: UUID | Unset = UNSET,
) -> Response[DeploymentTrafficChangeList | Problem]:
    """List recent deploys in the environment that a saved funnel can be compared around in a company
    project.

     The newest 50 deploys within the plan's event retention. Each entry is the moment one deployment of
    an app took all traffic from a different one, so an app's first deploy and a canary that was given
    up are absent. Requires the funnel_deployment_comparison platform flag in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        app (str | Unset):
        deployment (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentTrafficChangeList | Problem]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        app=app,
        deployment=deployment,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    deployment: UUID | Unset = UNSET,
) -> DeploymentTrafficChangeList | Problem | None:
    """List recent deploys in the environment that a saved funnel can be compared around in a company
    project.

     The newest 50 deploys within the plan's event retention. Each entry is the moment one deployment of
    an app took all traffic from a different one, so an app's first deploy and a canary that was given
    up are absent. Requires the funnel_deployment_comparison platform flag in a company project.

    Args:
        organization (str):
        slug (str):
        environment (str):
        app (str | Unset):
        deployment (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentTrafficChangeList | Problem
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            client=client,
            app=app,
            deployment=deployment,
        )
    ).parsed

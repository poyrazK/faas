from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.deployment_cache_preflight import DeploymentCachePreflight
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    deployment: UUID,
    *,
    plan_version: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["plan_version"] = plan_version

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/deployments/{deployment}/cache-preflight".format(
            slug=quote(str(slug), safe=""),
            deployment=quote(str(deployment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DeploymentCachePreflight | Problem | None:
    if response.status_code == 200:
        response_200 = DeploymentCachePreflight.from_dict(response.json())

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
) -> Response[DeploymentCachePreflight | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    plan_version: str | Unset = UNSET,
) -> Response[DeploymentCachePreflight | Problem]:
    """Check whether the saved cache routes are eligible on a production candidate.

     Runs anonymous GET checks against an already-running replica of the selected zero-traffic candidate
    or active production canary with final-step cache preparation enabled. Canary checks update the
    release’s advisory route results without waking the app or publishing responses.

    Args:
        slug (str):
        deployment (UUID):
        plan_version (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentCachePreflight | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        plan_version=plan_version,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    plan_version: str | Unset = UNSET,
) -> DeploymentCachePreflight | Problem | None:
    """Check whether the saved cache routes are eligible on a production candidate.

     Runs anonymous GET checks against an already-running replica of the selected zero-traffic candidate
    or active production canary with final-step cache preparation enabled. Canary checks update the
    release’s advisory route results without waking the app or publishing responses.

    Args:
        slug (str):
        deployment (UUID):
        plan_version (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentCachePreflight | Problem
    """

    return sync_detailed(
        slug=slug,
        deployment=deployment,
        client=client,
        plan_version=plan_version,
    ).parsed


async def asyncio_detailed(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    plan_version: str | Unset = UNSET,
) -> Response[DeploymentCachePreflight | Problem]:
    """Check whether the saved cache routes are eligible on a production candidate.

     Runs anonymous GET checks against an already-running replica of the selected zero-traffic candidate
    or active production canary with final-step cache preparation enabled. Canary checks update the
    release’s advisory route results without waking the app or publishing responses.

    Args:
        slug (str):
        deployment (UUID):
        plan_version (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentCachePreflight | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        plan_version=plan_version,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    plan_version: str | Unset = UNSET,
) -> DeploymentCachePreflight | Problem | None:
    """Check whether the saved cache routes are eligible on a production candidate.

     Runs anonymous GET checks against an already-running replica of the selected zero-traffic candidate
    or active production canary with final-step cache preparation enabled. Canary checks update the
    release’s advisory route results without waking the app or publishing responses.

    Args:
        slug (str):
        deployment (UUID):
        plan_version (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentCachePreflight | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            deployment=deployment,
            client=client,
            plan_version=plan_version,
        )
    ).parsed

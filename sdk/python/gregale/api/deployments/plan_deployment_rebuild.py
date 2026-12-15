from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.deployment_rebuild import DeploymentRebuild
from ...models.deployment_rebuild_request import DeploymentRebuildRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    *,
    body: DeploymentRebuildRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/deployments/{id}/rebuilds".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DeploymentRebuild | Problem | None:
    if response.status_code == 200:
        response_200 = DeploymentRebuild.from_dict(response.json())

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
) -> Response[DeploymentRebuild | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: DeploymentRebuildRequest,
) -> Response[DeploymentRebuild | Problem]:
    """Review a rebuild of an exact GitHub deployment.

     Pins the original commit and build root, current production release and check policy, and the
    selected build cache mode. Applying stages a new release at zero traffic.

    Args:
        id (str):
        body (DeploymentRebuildRequest): Choose the cache mode and verification inputs for
            rebuilding a retained deployment.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentRebuild | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: DeploymentRebuildRequest,
) -> DeploymentRebuild | Problem | None:
    """Review a rebuild of an exact GitHub deployment.

     Pins the original commit and build root, current production release and check policy, and the
    selected build cache mode. Applying stages a new release at zero traffic.

    Args:
        id (str):
        body (DeploymentRebuildRequest): Choose the cache mode and verification inputs for
            rebuilding a retained deployment.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentRebuild | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: DeploymentRebuildRequest,
) -> Response[DeploymentRebuild | Problem]:
    """Review a rebuild of an exact GitHub deployment.

     Pins the original commit and build root, current production release and check policy, and the
    selected build cache mode. Applying stages a new release at zero traffic.

    Args:
        id (str):
        body (DeploymentRebuildRequest): Choose the cache mode and verification inputs for
            rebuilding a retained deployment.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentRebuild | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: DeploymentRebuildRequest,
) -> DeploymentRebuild | Problem | None:
    """Review a rebuild of an exact GitHub deployment.

     Pins the original commit and build root, current production release and check policy, and the
    selected build cache mode. Applying stages a new release at zero traffic.

    Args:
        id (str):
        body (DeploymentRebuildRequest): Choose the cache mode and verification inputs for
            rebuilding a retained deployment.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentRebuild | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed

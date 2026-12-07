from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.deployment_check_retry import DeploymentCheckRetry
from ...models.deployment_check_retry_request import DeploymentCheckRetryRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    *,
    body: DeploymentCheckRetryRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/deployments/{id}/check-retries".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DeploymentCheckRetry | Problem | None:
    if response.status_code == 200:
        response_200 = DeploymentCheckRetry.from_dict(response.json())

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
) -> Response[DeploymentCheckRetry | Problem]:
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
    body: DeploymentCheckRetryRequest,
) -> Response[DeploymentCheckRetry | Problem]:
    """Review a failed Actions job on the exact staged deployment.

     Saves a review for the current zero-traffic candidate and its policy revision. Requires deployment
    write access and MFA when enforced.

    Args:
        id (str):
        body (DeploymentCheckRetryRequest): Select the required deployment check and explain why a
            retry is needed.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentCheckRetry | Problem]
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
    body: DeploymentCheckRetryRequest,
) -> DeploymentCheckRetry | Problem | None:
    """Review a failed Actions job on the exact staged deployment.

     Saves a review for the current zero-traffic candidate and its policy revision. Requires deployment
    write access and MFA when enforced.

    Args:
        id (str):
        body (DeploymentCheckRetryRequest): Select the required deployment check and explain why a
            retry is needed.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentCheckRetry | Problem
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
    body: DeploymentCheckRetryRequest,
) -> Response[DeploymentCheckRetry | Problem]:
    """Review a failed Actions job on the exact staged deployment.

     Saves a review for the current zero-traffic candidate and its policy revision. Requires deployment
    write access and MFA when enforced.

    Args:
        id (str):
        body (DeploymentCheckRetryRequest): Select the required deployment check and explain why a
            retry is needed.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentCheckRetry | Problem]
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
    body: DeploymentCheckRetryRequest,
) -> DeploymentCheckRetry | Problem | None:
    """Review a failed Actions job on the exact staged deployment.

     Saves a review for the current zero-traffic candidate and its policy revision. Requires deployment
    write access and MFA when enforced.

    Args:
        id (str):
        body (DeploymentCheckRetryRequest): Select the required deployment check and explain why a
            retry is needed.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentCheckRetry | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed

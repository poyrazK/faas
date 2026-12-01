from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.start_deployment_cache_candidate_request import StartDeploymentCacheCandidateRequest
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    deployment: UUID,
    *,
    body: StartDeploymentCacheCandidateRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/deployments/{deployment}/cache-preflight/start".format(
            slug=quote(str(slug), safe=""),
            deployment=quote(str(deployment), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Any | Problem | None:
    if response.status_code == 204:
        response_204 = cast(Any, None)
        return response_204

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

    if response.status_code == 504:
        response_504 = Problem.from_dict(response.json())

        return response_504

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Any | Problem]:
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
    body: StartDeploymentCacheCandidateRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[Any | Problem]:
    """Start a production cache candidate and wait for a ready instance.

     Explicitly starts the selected zero-traffic candidate when necessary. Starting a candidate may use
    billable compute. Follow a successful start with the cache check using the same plan version.

    Args:
        slug (str):
        deployment (UUID):
        idempotency_key (str | Unset):
        body (StartDeploymentCacheCandidateRequest): The saved cache plan version to check before
            starting a deployment candidate.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        body=body,
        idempotency_key=idempotency_key,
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
    body: StartDeploymentCacheCandidateRequest,
    idempotency_key: str | Unset = UNSET,
) -> Any | Problem | None:
    """Start a production cache candidate and wait for a ready instance.

     Explicitly starts the selected zero-traffic candidate when necessary. Starting a candidate may use
    billable compute. Follow a successful start with the cache check using the same plan version.

    Args:
        slug (str):
        deployment (UUID):
        idempotency_key (str | Unset):
        body (StartDeploymentCacheCandidateRequest): The saved cache plan version to check before
            starting a deployment candidate.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        slug=slug,
        deployment=deployment,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartDeploymentCacheCandidateRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[Any | Problem]:
    """Start a production cache candidate and wait for a ready instance.

     Explicitly starts the selected zero-traffic candidate when necessary. Starting a candidate may use
    billable compute. Follow a successful start with the cache check using the same plan version.

    Args:
        slug (str):
        deployment (UUID):
        idempotency_key (str | Unset):
        body (StartDeploymentCacheCandidateRequest): The saved cache plan version to check before
            starting a deployment candidate.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        deployment=deployment,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    deployment: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: StartDeploymentCacheCandidateRequest,
    idempotency_key: str | Unset = UNSET,
) -> Any | Problem | None:
    """Start a production cache candidate and wait for a ready instance.

     Explicitly starts the selected zero-traffic candidate when necessary. Starting a candidate may use
    billable compute. Follow a successful start with the cache check using the same plan version.

    Args:
        slug (str):
        deployment (UUID):
        idempotency_key (str | Unset):
        body (StartDeploymentCacheCandidateRequest): The saved cache plan version to check before
            starting a deployment candidate.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            deployment=deployment,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed

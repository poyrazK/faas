from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.binding_promotion_response import BindingPromotionResponse
from ...models.prepared_cache_promotion_request import PreparedCachePromotionRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: UUID,
    *,
    body: PreparedCachePromotionRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/deployments/{id}/promote-with-prepared-cache".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> BindingPromotionResponse | Problem | None:
    if response.status_code == 200:
        response_200 = BindingPromotionResponse.from_dict(response.json())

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

    if response.status_code == 500:
        response_500 = Problem.from_dict(response.json())

        return response_500

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[BindingPromotionResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: PreparedCachePromotionRequest,
) -> Response[BindingPromotionResponse | Problem]:
    """Prepare saved GET routes and move all production traffic to the candidate.

     Requires deployment and cache permissions. After release and binding checks pass, captures the saved
    routes from the running zero-traffic candidate. Every serving gateway stages the responses before
    the traffic change and prepared cache publication commit together.

    Args:
        id (UUID):
        body (PreparedCachePromotionRequest): The saved cache plan and readiness attempt to use
            when promoting a production candidate.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[BindingPromotionResponse | Problem]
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
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: PreparedCachePromotionRequest,
) -> BindingPromotionResponse | Problem | None:
    """Prepare saved GET routes and move all production traffic to the candidate.

     Requires deployment and cache permissions. After release and binding checks pass, captures the saved
    routes from the running zero-traffic candidate. Every serving gateway stages the responses before
    the traffic change and prepared cache publication commit together.

    Args:
        id (UUID):
        body (PreparedCachePromotionRequest): The saved cache plan and readiness attempt to use
            when promoting a production candidate.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        BindingPromotionResponse | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: PreparedCachePromotionRequest,
) -> Response[BindingPromotionResponse | Problem]:
    """Prepare saved GET routes and move all production traffic to the candidate.

     Requires deployment and cache permissions. After release and binding checks pass, captures the saved
    routes from the running zero-traffic candidate. Every serving gateway stages the responses before
    the traffic change and prepared cache publication commit together.

    Args:
        id (UUID):
        body (PreparedCachePromotionRequest): The saved cache plan and readiness attempt to use
            when promoting a production candidate.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[BindingPromotionResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: PreparedCachePromotionRequest,
) -> BindingPromotionResponse | Problem | None:
    """Prepare saved GET routes and move all production traffic to the candidate.

     Requires deployment and cache permissions. After release and binding checks pass, captures the saved
    routes from the running zero-traffic candidate. Every serving gateway stages the responses before
    the traffic change and prepared cache publication commit together.

    Args:
        id (UUID):
        body (PreparedCachePromotionRequest): The saved cache plan and readiness attempt to use
            when promoting a production candidate.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        BindingPromotionResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed

from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.queue_binding_response import QueueBindingResponse
from ...models.update_queue_binding_request import UpdateQueueBindingRequest
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
    id: str,
    *,
    body: UpdateQueueBindingRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "patch",
        "url": "/v1/orgs/{organization}/apps/{slug}/queue-bindings/{id}".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | QueueBindingResponse | None:
    if response.status_code == 200:
        response_200 = QueueBindingResponse.from_dict(response.json())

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
) -> Response[Problem | QueueBindingResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: UpdateQueueBindingRequest,
) -> Response[Problem | QueueBindingResponse]:
    """Organization queues: Update one queue binding

     Organization queues: Update one queue binding. Owners, admins and developers can configure and
    operate queues. Requires current membership and the corresponding credential scope. Mutations
    require organization billing adoption. IDs, messages, retries and receipts survive creator erasure.

    Args:
        organization (str):
        slug (str):
        id (str):
        body (UpdateQueueBindingRequest): Partial queue-binding update; omitted fields are
            unchanged.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | QueueBindingResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: UpdateQueueBindingRequest,
) -> Problem | QueueBindingResponse | None:
    """Organization queues: Update one queue binding

     Organization queues: Update one queue binding. Owners, admins and developers can configure and
    operate queues. Requires current membership and the corresponding credential scope. Mutations
    require organization billing adoption. IDs, messages, retries and receipts survive creator erasure.

    Args:
        organization (str):
        slug (str):
        id (str):
        body (UpdateQueueBindingRequest): Partial queue-binding update; omitted fields are
            unchanged.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | QueueBindingResponse
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: UpdateQueueBindingRequest,
) -> Response[Problem | QueueBindingResponse]:
    """Organization queues: Update one queue binding

     Organization queues: Update one queue binding. Owners, admins and developers can configure and
    operate queues. Requires current membership and the corresponding credential scope. Mutations
    require organization billing adoption. IDs, messages, retries and receipts survive creator erasure.

    Args:
        organization (str):
        slug (str):
        id (str):
        body (UpdateQueueBindingRequest): Partial queue-binding update; omitted fields are
            unchanged.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | QueueBindingResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: UpdateQueueBindingRequest,
) -> Problem | QueueBindingResponse | None:
    """Organization queues: Update one queue binding

     Organization queues: Update one queue binding. Owners, admins and developers can configure and
    operate queues. Requires current membership and the corresponding credential scope. Mutations
    require organization billing adoption. IDs, messages, retries and receipts survive creator erasure.

    Args:
        organization (str):
        slug (str):
        id (str):
        body (UpdateQueueBindingRequest): Partial queue-binding update; omitted fields are
            unchanged.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | QueueBindingResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            id=id,
            client=client,
            body=body,
        )
    ).parsed

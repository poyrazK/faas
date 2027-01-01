from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.create_queue_binding_request import CreateQueueBindingRequest
from ...models.problem import Problem
from ...models.queue_binding_response import QueueBindingResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    *,
    body: CreateQueueBindingRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/apps/{slug}/queue-bindings".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | QueueBindingResponse | None:
    if response.status_code == 201:
        response_201 = QueueBindingResponse.from_dict(response.json())

        return response_201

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
    *,
    client: AuthenticatedClient | Client,
    body: CreateQueueBindingRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[Problem | QueueBindingResponse]:
    """Organization queues: Create a first-class queue binding

     Organization queues: Create a first-class queue binding. Owners, admins and developers can configure
    and operate queues. Requires current membership and the corresponding credential scope. Mutations
    require organization billing adoption. IDs, messages, retries and receipts survive creator erasure.

    Args:
        organization (str):
        slug (str):
        idempotency_key (str | Unset):
        body (CreateQueueBindingRequest): Durable queue mapping. HTTP functions may use push mode;
            pull mode remains for worker/job workloads.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | QueueBindingResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateQueueBindingRequest,
    idempotency_key: str | Unset = UNSET,
) -> Problem | QueueBindingResponse | None:
    """Organization queues: Create a first-class queue binding

     Organization queues: Create a first-class queue binding. Owners, admins and developers can configure
    and operate queues. Requires current membership and the corresponding credential scope. Mutations
    require organization billing adoption. IDs, messages, retries and receipts survive creator erasure.

    Args:
        organization (str):
        slug (str):
        idempotency_key (str | Unset):
        body (CreateQueueBindingRequest): Durable queue mapping. HTTP functions may use push mode;
            pull mode remains for worker/job workloads.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | QueueBindingResponse
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateQueueBindingRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[Problem | QueueBindingResponse]:
    """Organization queues: Create a first-class queue binding

     Organization queues: Create a first-class queue binding. Owners, admins and developers can configure
    and operate queues. Requires current membership and the corresponding credential scope. Mutations
    require organization billing adoption. IDs, messages, retries and receipts survive creator erasure.

    Args:
        organization (str):
        slug (str):
        idempotency_key (str | Unset):
        body (CreateQueueBindingRequest): Durable queue mapping. HTTP functions may use push mode;
            pull mode remains for worker/job workloads.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | QueueBindingResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateQueueBindingRequest,
    idempotency_key: str | Unset = UNSET,
) -> Problem | QueueBindingResponse | None:
    """Organization queues: Create a first-class queue binding

     Organization queues: Create a first-class queue binding. Owners, admins and developers can configure
    and operate queues. Requires current membership and the corresponding credential scope. Mutations
    require organization billing adoption. IDs, messages, retries and receipts survive creator erasure.

    Args:
        organization (str):
        slug (str):
        idempotency_key (str | Unset):
        body (CreateQueueBindingRequest): Durable queue mapping. HTTP functions may use push mode;
            pull mode remains for worker/job workloads.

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
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed

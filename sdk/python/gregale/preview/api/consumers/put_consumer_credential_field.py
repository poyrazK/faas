from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.consumer_credential_field import ConsumerCredentialField
from ...models.problem import Problem
from ...models.put_consumer_credential_field_request import PutConsumerCredentialFieldRequest
from ...types import Response


def _get_kwargs(
    slug: str,
    name: str,
    *,
    body: PutConsumerCredentialFieldRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/consumer-credential-fields/{name}".format(
            slug=quote(str(slug), safe=""),
            name=quote(str(name), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> ConsumerCredentialField | Problem | None:
    if response.status_code == 200:
        response_200 = ConsumerCredentialField.from_dict(response.json())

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

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[ConsumerCredentialField | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutConsumerCredentialFieldRequest,
) -> Response[ConsumerCredentialField | Problem]:
    """Declare or change an upstream credential the app's consumers supply.

     Each consumer sets their own value. The gateway sends it on that
    consumer's requests only (header delivery) or the app reads it with
    the request's ticket (fetch delivery). A required field the consumer
    has not set is refused before the app wakes.

    Args:
        slug (str):
        name (str):
        body (PutConsumerCredentialFieldRequest): Declares or changes one upstream credential
            field.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConsumerCredentialField | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutConsumerCredentialFieldRequest,
) -> ConsumerCredentialField | Problem | None:
    """Declare or change an upstream credential the app's consumers supply.

     Each consumer sets their own value. The gateway sends it on that
    consumer's requests only (header delivery) or the app reads it with
    the request's ticket (fetch delivery). A required field the consumer
    has not set is refused before the app wakes.

    Args:
        slug (str):
        name (str):
        body (PutConsumerCredentialFieldRequest): Declares or changes one upstream credential
            field.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConsumerCredentialField | Problem
    """

    return sync_detailed(
        slug=slug,
        name=name,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutConsumerCredentialFieldRequest,
) -> Response[ConsumerCredentialField | Problem]:
    """Declare or change an upstream credential the app's consumers supply.

     Each consumer sets their own value. The gateway sends it on that
    consumer's requests only (header delivery) or the app reads it with
    the request's ticket (fetch delivery). A required field the consumer
    has not set is refused before the app wakes.

    Args:
        slug (str):
        name (str):
        body (PutConsumerCredentialFieldRequest): Declares or changes one upstream credential
            field.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[ConsumerCredentialField | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutConsumerCredentialFieldRequest,
) -> ConsumerCredentialField | Problem | None:
    """Declare or change an upstream credential the app's consumers supply.

     Each consumer sets their own value. The gateway sends it on that
    consumer's requests only (header delivery) or the app reads it with
    the request's ticket (fetch delivery). A required field the consumer
    has not set is refused before the app wakes.

    Args:
        slug (str):
        name (str):
        body (PutConsumerCredentialFieldRequest): Declares or changes one upstream credential
            field.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        ConsumerCredentialField | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            name=name,
            client=client,
            body=body,
        )
    ).parsed

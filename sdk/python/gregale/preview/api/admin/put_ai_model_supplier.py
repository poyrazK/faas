from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.put_ai_model_supplier_request import PutAIModelSupplierRequest
from ...types import Response


def _get_kwargs(
    supplier: str,
    *,
    body: PutAIModelSupplierRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/admin/ai-models/suppliers/{supplier}".format(
            supplier=quote(str(supplier), safe=""),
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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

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
    supplier: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutAIModelSupplierRequest,
) -> Response[Any | Problem]:
    """Add or replace an AI model supplier (operator-only).

     Requires an operator session with MFA and recent step-up. Omitting api_key keeps the stored key; a
    new origin needs a new key. Enabling needs a key and a resale approval.

    Args:
        supplier (str):
        body (PutAIModelSupplierRequest): A supplier to store.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        supplier=supplier,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    supplier: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutAIModelSupplierRequest,
) -> Any | Problem | None:
    """Add or replace an AI model supplier (operator-only).

     Requires an operator session with MFA and recent step-up. Omitting api_key keeps the stored key; a
    new origin needs a new key. Enabling needs a key and a resale approval.

    Args:
        supplier (str):
        body (PutAIModelSupplierRequest): A supplier to store.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        supplier=supplier,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    supplier: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutAIModelSupplierRequest,
) -> Response[Any | Problem]:
    """Add or replace an AI model supplier (operator-only).

     Requires an operator session with MFA and recent step-up. Omitting api_key keeps the stored key; a
    new origin needs a new key. Enabling needs a key and a resale approval.

    Args:
        supplier (str):
        body (PutAIModelSupplierRequest): A supplier to store.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        supplier=supplier,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    supplier: str,
    *,
    client: AuthenticatedClient | Client,
    body: PutAIModelSupplierRequest,
) -> Any | Problem | None:
    """Add or replace an AI model supplier (operator-only).

     Requires an operator session with MFA and recent step-up. Omitting api_key keeps the stored key; a
    new origin needs a new key. Enabling needs a key and a resale approval.

    Args:
        supplier (str):
        body (PutAIModelSupplierRequest): A supplier to store.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            supplier=supplier,
            client=client,
            body=body,
        )
    ).parsed

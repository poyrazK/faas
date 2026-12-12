import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.advance_operator_multipart_retry_confirm import (
    AdvanceOperatorMultipartRetryConfirm,
)
from ...models.advance_operator_multipart_retry_operation import (
    AdvanceOperatorMultipartRetryOperation,
)
from ...models.operator_multipart_retry_response import OperatorMultipartRetryResponse
from ...models.problem import Problem
from ...types import UNSET, Response


def _get_kwargs(
    id: UUID,
    *,
    operation: AdvanceOperatorMultipartRetryOperation,
    expected_retry_at: datetime.datetime,
    confirm: AdvanceOperatorMultipartRetryConfirm,
    reason: str,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_operation: str = operation
    params["operation"] = json_operation

    json_expected_retry_at = expected_retry_at.isoformat()
    params["expected_retry_at"] = json_expected_retry_at

    json_confirm: str = confirm
    params["confirm"] = json_confirm

    params["reason"] = reason

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/admin/ops/object-storage/multipart-recovery/{id}/retry".format(
            id=quote(str(id), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> OperatorMultipartRetryResponse | Problem | None:
    if response.status_code == 200:
        response_200 = OperatorMultipartRetryResponse.from_dict(response.json())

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
) -> Response[OperatorMultipartRetryResponse | Problem]:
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
    operation: AdvanceOperatorMultipartRetryOperation,
    expected_retry_at: datetime.datetime,
    confirm: AdvanceOperatorMultipartRetryConfirm,
    reason: str,
) -> Response[OperatorMultipartRetryResponse | Problem]:
    """Advance one eligible scheduled multipart retry.

     The observed operation and retry time must still match. The recovery
    worker claims the upload normally. Requires recent operator MFA step-up
    and an Idempotency-Key. The schedule change and audit record commit together.

    Args:
        id (UUID):
        operation (AdvanceOperatorMultipartRetryOperation):
        expected_retry_at (datetime.datetime):  Example: 2026-12-05T12:34:56.123456Z.
        confirm (AdvanceOperatorMultipartRetryConfirm):
        reason (str):  Example: provider_config_repaired.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OperatorMultipartRetryResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        operation=operation,
        expected_retry_at=expected_retry_at,
        confirm=confirm,
        reason=reason,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    operation: AdvanceOperatorMultipartRetryOperation,
    expected_retry_at: datetime.datetime,
    confirm: AdvanceOperatorMultipartRetryConfirm,
    reason: str,
) -> OperatorMultipartRetryResponse | Problem | None:
    """Advance one eligible scheduled multipart retry.

     The observed operation and retry time must still match. The recovery
    worker claims the upload normally. Requires recent operator MFA step-up
    and an Idempotency-Key. The schedule change and audit record commit together.

    Args:
        id (UUID):
        operation (AdvanceOperatorMultipartRetryOperation):
        expected_retry_at (datetime.datetime):  Example: 2026-12-05T12:34:56.123456Z.
        confirm (AdvanceOperatorMultipartRetryConfirm):
        reason (str):  Example: provider_config_repaired.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OperatorMultipartRetryResponse | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        operation=operation,
        expected_retry_at=expected_retry_at,
        confirm=confirm,
        reason=reason,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    operation: AdvanceOperatorMultipartRetryOperation,
    expected_retry_at: datetime.datetime,
    confirm: AdvanceOperatorMultipartRetryConfirm,
    reason: str,
) -> Response[OperatorMultipartRetryResponse | Problem]:
    """Advance one eligible scheduled multipart retry.

     The observed operation and retry time must still match. The recovery
    worker claims the upload normally. Requires recent operator MFA step-up
    and an Idempotency-Key. The schedule change and audit record commit together.

    Args:
        id (UUID):
        operation (AdvanceOperatorMultipartRetryOperation):
        expected_retry_at (datetime.datetime):  Example: 2026-12-05T12:34:56.123456Z.
        confirm (AdvanceOperatorMultipartRetryConfirm):
        reason (str):  Example: provider_config_repaired.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[OperatorMultipartRetryResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        operation=operation,
        expected_retry_at=expected_retry_at,
        confirm=confirm,
        reason=reason,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
    operation: AdvanceOperatorMultipartRetryOperation,
    expected_retry_at: datetime.datetime,
    confirm: AdvanceOperatorMultipartRetryConfirm,
    reason: str,
) -> OperatorMultipartRetryResponse | Problem | None:
    """Advance one eligible scheduled multipart retry.

     The observed operation and retry time must still match. The recovery
    worker claims the upload normally. Requires recent operator MFA step-up
    and an Idempotency-Key. The schedule change and audit record commit together.

    Args:
        id (UUID):
        operation (AdvanceOperatorMultipartRetryOperation):
        expected_retry_at (datetime.datetime):  Example: 2026-12-05T12:34:56.123456Z.
        confirm (AdvanceOperatorMultipartRetryConfirm):
        reason (str):  Example: provider_config_repaired.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        OperatorMultipartRetryResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            operation=operation,
            expected_retry_at=expected_retry_at,
            confirm=confirm,
            reason=reason,
        )
    ).parsed

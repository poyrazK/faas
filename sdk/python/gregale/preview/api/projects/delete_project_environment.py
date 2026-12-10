from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    environment: str,
    *,
    retire_deployments: bool | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    params: dict[str, Any] = {}

    params["retire_deployments"] = retire_deployments

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/projects/{slug}/environments/{environment}".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
        "params": params,
    }

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Any | Problem | None:
    if response.status_code == 202:
        response_202 = cast(Any, None)
        return response_202

    if response.status_code == 204:
        response_204 = cast(Any, None)
        return response_204

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Any | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    retire_deployments: bool | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> Response[Any | Problem]:
    """Delete an unused project environment.

     Deletes only an unprotected, non-production environment that has no
    live releases. Configuration, approval history, and owned pending or
    finished asynchronous work are removed atomically. Production, protected
    environments, and environments still serving a live release return 409.
    Running work or an unreleased execution reservation returns 409 with
    code environment_work_busy; wait for completion or claim recovery and
    retry. Inconsistent work ownership returns environment_work_ownership_conflict
    without deleting the environment. Cancellation receipts are retained.
    If managed resources cannot be revoked immediately, cleanup is durably queued and
    retried; the deleted environment returns 202 while cleanup is pending.
    With retire_deployments=true the environment's live deployments are
    superseded and in-flight ones cancelled in the same transaction, so an
    environment still serving a release can be torn down.

    Args:
        slug (str):
        environment (str):
        retire_deployments (bool | Unset):
        idempotency_key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        retire_deployments=retire_deployments,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    retire_deployments: bool | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> Any | Problem | None:
    """Delete an unused project environment.

     Deletes only an unprotected, non-production environment that has no
    live releases. Configuration, approval history, and owned pending or
    finished asynchronous work are removed atomically. Production, protected
    environments, and environments still serving a live release return 409.
    Running work or an unreleased execution reservation returns 409 with
    code environment_work_busy; wait for completion or claim recovery and
    retry. Inconsistent work ownership returns environment_work_ownership_conflict
    without deleting the environment. Cancellation receipts are retained.
    If managed resources cannot be revoked immediately, cleanup is durably queued and
    retried; the deleted environment returns 202 while cleanup is pending.
    With retire_deployments=true the environment's live deployments are
    superseded and in-flight ones cancelled in the same transaction, so an
    environment still serving a release can be torn down.

    Args:
        slug (str):
        environment (str):
        retire_deployments (bool | Unset):
        idempotency_key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        client=client,
        retire_deployments=retire_deployments,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    retire_deployments: bool | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> Response[Any | Problem]:
    """Delete an unused project environment.

     Deletes only an unprotected, non-production environment that has no
    live releases. Configuration, approval history, and owned pending or
    finished asynchronous work are removed atomically. Production, protected
    environments, and environments still serving a live release return 409.
    Running work or an unreleased execution reservation returns 409 with
    code environment_work_busy; wait for completion or claim recovery and
    retry. Inconsistent work ownership returns environment_work_ownership_conflict
    without deleting the environment. Cancellation receipts are retained.
    If managed resources cannot be revoked immediately, cleanup is durably queued and
    retried; the deleted environment returns 202 while cleanup is pending.
    With retire_deployments=true the environment's live deployments are
    superseded and in-flight ones cancelled in the same transaction, so an
    environment still serving a release can be torn down.

    Args:
        slug (str):
        environment (str):
        retire_deployments (bool | Unset):
        idempotency_key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        retire_deployments=retire_deployments,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    retire_deployments: bool | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> Any | Problem | None:
    """Delete an unused project environment.

     Deletes only an unprotected, non-production environment that has no
    live releases. Configuration, approval history, and owned pending or
    finished asynchronous work are removed atomically. Production, protected
    environments, and environments still serving a live release return 409.
    Running work or an unreleased execution reservation returns 409 with
    code environment_work_busy; wait for completion or claim recovery and
    retry. Inconsistent work ownership returns environment_work_ownership_conflict
    without deleting the environment. Cancellation receipts are retained.
    If managed resources cannot be revoked immediately, cleanup is durably queued and
    retried; the deleted environment returns 202 while cleanup is pending.
    With retire_deployments=true the environment's live deployments are
    superseded and in-flight ones cancelled in the same transaction, so an
    environment still serving a release can be torn down.

    Args:
        slug (str):
        environment (str):
        retire_deployments (bool | Unset):
        idempotency_key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            retire_deployments=retire_deployments,
            idempotency_key=idempotency_key,
        )
    ).parsed

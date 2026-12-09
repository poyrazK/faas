from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.app_restart_not_running_response import AppRestartNotRunningResponse
from ...models.app_restart_response import AppRestartResponse
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    fresh: bool | Unset = False,
    scope: str | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    params: dict[str, Any] = {}

    params["fresh"] = fresh

    params["scope"] = scope

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/restart".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AppRestartNotRunningResponse | AppRestartResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AppRestartNotRunningResponse.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = AppRestartResponse.from_dict(response.json())

        return response_202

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
) -> Response[AppRestartNotRunningResponse | AppRestartResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    fresh: bool | Unset = False,
    scope: str | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> Response[AppRestartNotRunningResponse | AppRestartResponse | Problem]:
    """Restart an app.

     Parks every live instance, captures a fresh snapshot, and queues one
    replacement wake. Requests are single-flight per app; the returned
    wake_id identifies the replacement wake in the wake timeline. With
    `fresh=true`, destroys live instances without capturing process memory,
    invalidates cached snapshots, and cold-boots with the latest environment
    and secrets. The fresh path is durably queued.
    For `fresh=true`, use the returned `wake_id` with
    `GET /v1/apps/{slug}/runtime-config-restarts/{wake_id}` to inspect
    queued, running, retrying, completed, or failed status and any safe
    failure reason.
    With `fresh=true&scope=<env>`, only the deployment serving that
    environment restarts, so a staging secret change leaves production
    running. `production` resolves to the scope serving it; the default
    lane, and any scope that is not a project environment, restart every
    live deployment. When nothing of the environment is running the
    response is `200` with `not_running` (AppRestartNotRunningResponse):
    its next wake boots with the current configuration.

    Args:
        slug (str):
        fresh (bool | Unset):  Default: False.
        scope (str | Unset):
        idempotency_key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AppRestartNotRunningResponse | AppRestartResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        fresh=fresh,
        scope=scope,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    fresh: bool | Unset = False,
    scope: str | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> AppRestartNotRunningResponse | AppRestartResponse | Problem | None:
    """Restart an app.

     Parks every live instance, captures a fresh snapshot, and queues one
    replacement wake. Requests are single-flight per app; the returned
    wake_id identifies the replacement wake in the wake timeline. With
    `fresh=true`, destroys live instances without capturing process memory,
    invalidates cached snapshots, and cold-boots with the latest environment
    and secrets. The fresh path is durably queued.
    For `fresh=true`, use the returned `wake_id` with
    `GET /v1/apps/{slug}/runtime-config-restarts/{wake_id}` to inspect
    queued, running, retrying, completed, or failed status and any safe
    failure reason.
    With `fresh=true&scope=<env>`, only the deployment serving that
    environment restarts, so a staging secret change leaves production
    running. `production` resolves to the scope serving it; the default
    lane, and any scope that is not a project environment, restart every
    live deployment. When nothing of the environment is running the
    response is `200` with `not_running` (AppRestartNotRunningResponse):
    its next wake boots with the current configuration.

    Args:
        slug (str):
        fresh (bool | Unset):  Default: False.
        scope (str | Unset):
        idempotency_key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AppRestartNotRunningResponse | AppRestartResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        fresh=fresh,
        scope=scope,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    fresh: bool | Unset = False,
    scope: str | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> Response[AppRestartNotRunningResponse | AppRestartResponse | Problem]:
    """Restart an app.

     Parks every live instance, captures a fresh snapshot, and queues one
    replacement wake. Requests are single-flight per app; the returned
    wake_id identifies the replacement wake in the wake timeline. With
    `fresh=true`, destroys live instances without capturing process memory,
    invalidates cached snapshots, and cold-boots with the latest environment
    and secrets. The fresh path is durably queued.
    For `fresh=true`, use the returned `wake_id` with
    `GET /v1/apps/{slug}/runtime-config-restarts/{wake_id}` to inspect
    queued, running, retrying, completed, or failed status and any safe
    failure reason.
    With `fresh=true&scope=<env>`, only the deployment serving that
    environment restarts, so a staging secret change leaves production
    running. `production` resolves to the scope serving it; the default
    lane, and any scope that is not a project environment, restart every
    live deployment. When nothing of the environment is running the
    response is `200` with `not_running` (AppRestartNotRunningResponse):
    its next wake boots with the current configuration.

    Args:
        slug (str):
        fresh (bool | Unset):  Default: False.
        scope (str | Unset):
        idempotency_key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AppRestartNotRunningResponse | AppRestartResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        fresh=fresh,
        scope=scope,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    fresh: bool | Unset = False,
    scope: str | Unset = UNSET,
    idempotency_key: str | Unset = UNSET,
) -> AppRestartNotRunningResponse | AppRestartResponse | Problem | None:
    """Restart an app.

     Parks every live instance, captures a fresh snapshot, and queues one
    replacement wake. Requests are single-flight per app; the returned
    wake_id identifies the replacement wake in the wake timeline. With
    `fresh=true`, destroys live instances without capturing process memory,
    invalidates cached snapshots, and cold-boots with the latest environment
    and secrets. The fresh path is durably queued.
    For `fresh=true`, use the returned `wake_id` with
    `GET /v1/apps/{slug}/runtime-config-restarts/{wake_id}` to inspect
    queued, running, retrying, completed, or failed status and any safe
    failure reason.
    With `fresh=true&scope=<env>`, only the deployment serving that
    environment restarts, so a staging secret change leaves production
    running. `production` resolves to the scope serving it; the default
    lane, and any scope that is not a project environment, restart every
    live deployment. When nothing of the environment is running the
    response is `200` with `not_running` (AppRestartNotRunningResponse):
    its next wake boots with the current configuration.

    Args:
        slug (str):
        fresh (bool | Unset):  Default: False.
        scope (str | Unset):
        idempotency_key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AppRestartNotRunningResponse | AppRestartResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            fresh=fresh,
            scope=scope,
            idempotency_key=idempotency_key,
        )
    ).parsed

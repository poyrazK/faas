from http import HTTPStatus
from typing import Any, cast

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    app: str | Unset = UNSET,
    scope: str | Unset = UNSET,
    group: str | Unset = UNSET,
    project: str | Unset = UNSET,
    environment: str | Unset = UNSET,
    default: bool | Unset = UNSET,
    key: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["app"] = app

    params["scope"] = scope

    params["group"] = group

    params["project"] = project

    params["environment"] = environment

    params["default"] = default

    params["key"] = key

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/secret-rotation-policies",
        "params": params,
    }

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
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    scope: str | Unset = UNSET,
    group: str | Unset = UNSET,
    project: str | Unset = UNSET,
    environment: str | Unset = UNSET,
    default: bool | Unset = UNSET,
    key: str | Unset = UNSET,
) -> Response[Any | Problem]:
    """Clear a secret rotation policy.

     The target is named in the query string as for a PUT body.

    Args:
        app (str | Unset):
        scope (str | Unset):
        group (str | Unset):
        project (str | Unset):
        environment (str | Unset):
        default (bool | Unset):
        key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        app=app,
        scope=scope,
        group=group,
        project=project,
        environment=environment,
        default=default,
        key=key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    scope: str | Unset = UNSET,
    group: str | Unset = UNSET,
    project: str | Unset = UNSET,
    environment: str | Unset = UNSET,
    default: bool | Unset = UNSET,
    key: str | Unset = UNSET,
) -> Any | Problem | None:
    """Clear a secret rotation policy.

     The target is named in the query string as for a PUT body.

    Args:
        app (str | Unset):
        scope (str | Unset):
        group (str | Unset):
        project (str | Unset):
        environment (str | Unset):
        default (bool | Unset):
        key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        client=client,
        app=app,
        scope=scope,
        group=group,
        project=project,
        environment=environment,
        default=default,
        key=key,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    scope: str | Unset = UNSET,
    group: str | Unset = UNSET,
    project: str | Unset = UNSET,
    environment: str | Unset = UNSET,
    default: bool | Unset = UNSET,
    key: str | Unset = UNSET,
) -> Response[Any | Problem]:
    """Clear a secret rotation policy.

     The target is named in the query string as for a PUT body.

    Args:
        app (str | Unset):
        scope (str | Unset):
        group (str | Unset):
        project (str | Unset):
        environment (str | Unset):
        default (bool | Unset):
        key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        app=app,
        scope=scope,
        group=group,
        project=project,
        environment=environment,
        default=default,
        key=key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    scope: str | Unset = UNSET,
    group: str | Unset = UNSET,
    project: str | Unset = UNSET,
    environment: str | Unset = UNSET,
    default: bool | Unset = UNSET,
    key: str | Unset = UNSET,
) -> Any | Problem | None:
    """Clear a secret rotation policy.

     The target is named in the query string as for a PUT body.

    Args:
        app (str | Unset):
        scope (str | Unset):
        group (str | Unset):
        project (str | Unset):
        environment (str | Unset):
        default (bool | Unset):
        key (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            app=app,
            scope=scope,
            group=group,
            project=project,
            environment=environment,
            default=default,
            key=key,
        )
    ).parsed

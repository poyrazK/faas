from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.stop_app_scope_response import StopAppScopeResponse
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/environments/{environment}/stop".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | StopAppScopeResponse | None:
    if response.status_code == 200:
        response_200 = StopAppScopeResponse.from_dict(response.json())

        return response_200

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

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | StopAppScopeResponse]:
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
) -> Response[Problem | StopAppScopeResponse]:
    """Stop serving a standalone app's non-production scope.

     Cancels the scope's in-flight deployments and stops its live ones,
    so its URL stops answering and its instances drain. The scope's
    variables, secrets and policies stay; a later deploy to it serves
    again. Stopping a scope with nothing serving returns zero counts.
    Production is refused with 422 (app_scope_production), and an app in
    a project with 409 (app_scope_in_project): its environments are
    deleted instead.

    Args:
        slug (str):
        environment (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | StopAppScopeResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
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
) -> Problem | StopAppScopeResponse | None:
    """Stop serving a standalone app's non-production scope.

     Cancels the scope's in-flight deployments and stops its live ones,
    so its URL stops answering and its instances drain. The scope's
    variables, secrets and policies stay; a later deploy to it serves
    again. Stopping a scope with nothing serving returns zero counts.
    Production is refused with 422 (app_scope_production), and an app in
    a project with 409 (app_scope_in_project): its environments are
    deleted instead.

    Args:
        slug (str):
        environment (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | StopAppScopeResponse
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | StopAppScopeResponse]:
    """Stop serving a standalone app's non-production scope.

     Cancels the scope's in-flight deployments and stops its live ones,
    so its URL stops answering and its instances drain. The scope's
    variables, secrets and policies stay; a later deploy to it serves
    again. Stopping a scope with nothing serving returns zero counts.
    Production is refused with 422 (app_scope_production), and an app in
    a project with 409 (app_scope_in_project): its environments are
    deleted instead.

    Args:
        slug (str):
        environment (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | StopAppScopeResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | StopAppScopeResponse | None:
    """Stop serving a standalone app's non-production scope.

     Cancels the scope's in-flight deployments and stops its live ones,
    so its URL stops answering and its instances drain. The scope's
    variables, secrets and policies stay; a later deploy to it serves
    again. Stopping a scope with nothing serving returns zero counts.
    Production is refused with 422 (app_scope_production), and an app in
    a project with 409 (app_scope_in_project): its environments are
    deleted instead.

    Args:
        slug (str):
        environment (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | StopAppScopeResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
        )
    ).parsed

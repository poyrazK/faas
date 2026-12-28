from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.plan_project_release_start_environment import (
    PlanProjectReleaseStartEnvironment,
)
from ...models.problem import Problem
from ...models.project_release_start_plan import ProjectReleaseStartPlan
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    environment: PlanProjectReleaseStartEnvironment,
    *,
    replace_production_values: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["replace_production_values"] = replace_production_values

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/projects/{slug}/environments/{environment}/release-sets/start".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectReleaseStartPlan | None:
    if response.status_code == 200:
        response_200 = ProjectReleaseStartPlan.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProjectReleaseStartPlan]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: PlanProjectReleaseStartEnvironment,
    *,
    client: AuthenticatedClient | Client,
    replace_production_values: bool | Unset = False,
) -> Response[Problem | ProjectReleaseStartPlan]:
    """Plan a project's first production release set (preview).

     Lists the running deployment each app keeps, the names of the variables and secrets copied with it,
    and everything that blocks the start. It changes nothing and returns no value.

    Args:
        slug (str):
        environment (PlanProjectReleaseStartEnvironment):
        replace_production_values (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectReleaseStartPlan]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        replace_production_values=replace_production_values,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: PlanProjectReleaseStartEnvironment,
    *,
    client: AuthenticatedClient | Client,
    replace_production_values: bool | Unset = False,
) -> Problem | ProjectReleaseStartPlan | None:
    """Plan a project's first production release set (preview).

     Lists the running deployment each app keeps, the names of the variables and secrets copied with it,
    and everything that blocks the start. It changes nothing and returns no value.

    Args:
        slug (str):
        environment (PlanProjectReleaseStartEnvironment):
        replace_production_values (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectReleaseStartPlan
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        client=client,
        replace_production_values=replace_production_values,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: PlanProjectReleaseStartEnvironment,
    *,
    client: AuthenticatedClient | Client,
    replace_production_values: bool | Unset = False,
) -> Response[Problem | ProjectReleaseStartPlan]:
    """Plan a project's first production release set (preview).

     Lists the running deployment each app keeps, the names of the variables and secrets copied with it,
    and everything that blocks the start. It changes nothing and returns no value.

    Args:
        slug (str):
        environment (PlanProjectReleaseStartEnvironment):
        replace_production_values (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectReleaseStartPlan]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        replace_production_values=replace_production_values,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: PlanProjectReleaseStartEnvironment,
    *,
    client: AuthenticatedClient | Client,
    replace_production_values: bool | Unset = False,
) -> Problem | ProjectReleaseStartPlan | None:
    """Plan a project's first production release set (preview).

     Lists the running deployment each app keeps, the names of the variables and secrets copied with it,
    and everything that blocks the start. It changes nothing and returns no value.

    Args:
        slug (str):
        environment (PlanProjectReleaseStartEnvironment):
        replace_production_values (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectReleaseStartPlan
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            replace_production_values=replace_production_values,
        )
    ).parsed

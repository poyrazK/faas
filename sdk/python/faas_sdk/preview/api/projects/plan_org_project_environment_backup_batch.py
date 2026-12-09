from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_environment_backup_batch_plan import ProjectEnvironmentBackupBatchPlan
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    *,
    include_at_risk: bool | Unset = False,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["include_at_risk"] = include_at_risk

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/backup-refreshes/plan".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectEnvironmentBackupBatchPlan:
    if response.status_code == 200:
        response_200 = ProjectEnvironmentBackupBatchPlan.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProjectEnvironmentBackupBatchPlan]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    include_at_risk: bool | Unset = False,
) -> Response[Problem | ProjectEnvironmentBackupBatchPlan]:
    """Review exact scheduled backup refresh targets for an environment (organization scope).

     Returns one entry per bound database, the saved policy, and the exact private destinations for
    refreshes requiring approval (organization backup refreshes plan read).

    Args:
        organization (str):
        slug (str):
        environment (str):
        include_at_risk (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupBatchPlan]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        include_at_risk=include_at_risk,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    include_at_risk: bool | Unset = False,
) -> Problem | ProjectEnvironmentBackupBatchPlan | None:
    """Review exact scheduled backup refresh targets for an environment (organization scope).

     Returns one entry per bound database, the saved policy, and the exact private destinations for
    refreshes requiring approval (organization backup refreshes plan read).

    Args:
        organization (str):
        slug (str):
        environment (str):
        include_at_risk (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupBatchPlan
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        client=client,
        include_at_risk=include_at_risk,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    include_at_risk: bool | Unset = False,
) -> Response[Problem | ProjectEnvironmentBackupBatchPlan]:
    """Review exact scheduled backup refresh targets for an environment (organization scope).

     Returns one entry per bound database, the saved policy, and the exact private destinations for
    refreshes requiring approval (organization backup refreshes plan read).

    Args:
        organization (str):
        slug (str):
        environment (str):
        include_at_risk (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentBackupBatchPlan]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        include_at_risk=include_at_risk,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    include_at_risk: bool | Unset = False,
) -> Problem | ProjectEnvironmentBackupBatchPlan | None:
    """Review exact scheduled backup refresh targets for an environment (organization scope).

     Returns one entry per bound database, the saved policy, and the exact private destinations for
    refreshes requiring approval (organization backup refreshes plan read).

    Args:
        organization (str):
        slug (str):
        environment (str):
        include_at_risk (bool | Unset):  Default: False.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentBackupBatchPlan
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            client=client,
            include_at_risk=include_at_risk,
        )
    ).parsed

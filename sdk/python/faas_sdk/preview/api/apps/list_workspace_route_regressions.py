from http import HTTPStatus
from typing import Any
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.list_workspace_route_regressions_outcome import (
    ListWorkspaceRouteRegressionsOutcome,
)
from ...models.list_workspace_route_regressions_view import (
    ListWorkspaceRouteRegressionsView,
)
from ...models.problem import Problem
from ...models.workspace_route_regressions_response import (
    WorkspaceRouteRegressionsResponse,
)
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
    view: ListWorkspaceRouteRegressionsView | Unset = ListWorkspaceRouteRegressionsView.OPEN,
    app: str | Unset = UNSET,
    route: str | Unset = UNSET,
    release: str | Unset = UNSET,
    affected_release: UUID | Unset = UNSET,
    outcome: ListWorkspaceRouteRegressionsOutcome | Unset = UNSET,
    offset: int | Unset = 0,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["org"] = org

    params["project"] = project

    json_view: str | Unset = UNSET
    if not isinstance(view, Unset):
        json_view = view.value

    params["view"] = json_view

    params["app"] = app

    params["route"] = route

    params["release"] = release

    json_affected_release: str | Unset = UNSET
    if not isinstance(affected_release, Unset):
        json_affected_release = str(affected_release)
    params["affected_release"] = json_affected_release

    json_outcome: str | Unset = UNSET
    if not isinstance(outcome, Unset):
        json_outcome = outcome.value

    params["outcome"] = json_outcome

    params["offset"] = offset

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/analytics/route-regressions",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | WorkspaceRouteRegressionsResponse | None:
    if response.status_code == 200:
        response_200 = WorkspaceRouteRegressionsResponse.from_dict(response.json())

        return response_200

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
) -> Response[Problem | WorkspaceRouteRegressionsResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
    view: ListWorkspaceRouteRegressionsView | Unset = ListWorkspaceRouteRegressionsView.OPEN,
    app: str | Unset = UNSET,
    route: str | Unset = UNSET,
    release: str | Unset = UNSET,
    affected_release: UUID | Unset = UNSET,
    outcome: ListWorkspaceRouteRegressionsOutcome | Unset = UNSET,
    offset: int | Unset = 0,
) -> Response[Problem | WorkspaceRouteRegressionsResponse]:
    """List open route regressions or retained incident history.

     The default view returns recent open findings from enabled production monitors.
    Use history to read saved investigations from the same workspace scope, including
    rollback verification. The history ranks unresolved outcomes by the lower estimate
    of excess breaches and then shows past outcomes in reverse update order.

    Args:
        org (str | Unset):
        project (str | Unset):
        view (ListWorkspaceRouteRegressionsView | Unset):  Default:
            ListWorkspaceRouteRegressionsView.OPEN.
        app (str | Unset):
        route (str | Unset):
        release (str | Unset):
        affected_release (UUID | Unset):
        outcome (ListWorkspaceRouteRegressionsOutcome | Unset):
        offset (int | Unset):  Default: 0.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | WorkspaceRouteRegressionsResponse]
    """

    kwargs = _get_kwargs(
        org=org,
        project=project,
        view=view,
        app=app,
        route=route,
        release=release,
        affected_release=affected_release,
        outcome=outcome,
        offset=offset,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
    view: ListWorkspaceRouteRegressionsView | Unset = ListWorkspaceRouteRegressionsView.OPEN,
    app: str | Unset = UNSET,
    route: str | Unset = UNSET,
    release: str | Unset = UNSET,
    affected_release: UUID | Unset = UNSET,
    outcome: ListWorkspaceRouteRegressionsOutcome | Unset = UNSET,
    offset: int | Unset = 0,
) -> Problem | WorkspaceRouteRegressionsResponse | None:
    """List open route regressions or retained incident history.

     The default view returns recent open findings from enabled production monitors.
    Use history to read saved investigations from the same workspace scope, including
    rollback verification. The history ranks unresolved outcomes by the lower estimate
    of excess breaches and then shows past outcomes in reverse update order.

    Args:
        org (str | Unset):
        project (str | Unset):
        view (ListWorkspaceRouteRegressionsView | Unset):  Default:
            ListWorkspaceRouteRegressionsView.OPEN.
        app (str | Unset):
        route (str | Unset):
        release (str | Unset):
        affected_release (UUID | Unset):
        outcome (ListWorkspaceRouteRegressionsOutcome | Unset):
        offset (int | Unset):  Default: 0.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | WorkspaceRouteRegressionsResponse
    """

    return sync_detailed(
        client=client,
        org=org,
        project=project,
        view=view,
        app=app,
        route=route,
        release=release,
        affected_release=affected_release,
        outcome=outcome,
        offset=offset,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
    view: ListWorkspaceRouteRegressionsView | Unset = ListWorkspaceRouteRegressionsView.OPEN,
    app: str | Unset = UNSET,
    route: str | Unset = UNSET,
    release: str | Unset = UNSET,
    affected_release: UUID | Unset = UNSET,
    outcome: ListWorkspaceRouteRegressionsOutcome | Unset = UNSET,
    offset: int | Unset = 0,
) -> Response[Problem | WorkspaceRouteRegressionsResponse]:
    """List open route regressions or retained incident history.

     The default view returns recent open findings from enabled production monitors.
    Use history to read saved investigations from the same workspace scope, including
    rollback verification. The history ranks unresolved outcomes by the lower estimate
    of excess breaches and then shows past outcomes in reverse update order.

    Args:
        org (str | Unset):
        project (str | Unset):
        view (ListWorkspaceRouteRegressionsView | Unset):  Default:
            ListWorkspaceRouteRegressionsView.OPEN.
        app (str | Unset):
        route (str | Unset):
        release (str | Unset):
        affected_release (UUID | Unset):
        outcome (ListWorkspaceRouteRegressionsOutcome | Unset):
        offset (int | Unset):  Default: 0.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | WorkspaceRouteRegressionsResponse]
    """

    kwargs = _get_kwargs(
        org=org,
        project=project,
        view=view,
        app=app,
        route=route,
        release=release,
        affected_release=affected_release,
        outcome=outcome,
        offset=offset,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    org: str | Unset = UNSET,
    project: str | Unset = UNSET,
    view: ListWorkspaceRouteRegressionsView | Unset = ListWorkspaceRouteRegressionsView.OPEN,
    app: str | Unset = UNSET,
    route: str | Unset = UNSET,
    release: str | Unset = UNSET,
    affected_release: UUID | Unset = UNSET,
    outcome: ListWorkspaceRouteRegressionsOutcome | Unset = UNSET,
    offset: int | Unset = 0,
) -> Problem | WorkspaceRouteRegressionsResponse | None:
    """List open route regressions or retained incident history.

     The default view returns recent open findings from enabled production monitors.
    Use history to read saved investigations from the same workspace scope, including
    rollback verification. The history ranks unresolved outcomes by the lower estimate
    of excess breaches and then shows past outcomes in reverse update order.

    Args:
        org (str | Unset):
        project (str | Unset):
        view (ListWorkspaceRouteRegressionsView | Unset):  Default:
            ListWorkspaceRouteRegressionsView.OPEN.
        app (str | Unset):
        route (str | Unset):
        release (str | Unset):
        affected_release (UUID | Unset):
        outcome (ListWorkspaceRouteRegressionsOutcome | Unset):
        offset (int | Unset):  Default: 0.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | WorkspaceRouteRegressionsResponse
    """

    return (
        await asyncio_detailed(
            client=client,
            org=org,
            project=project,
            view=view,
            app=app,
            route=route,
            release=release,
            affected_release=affected_release,
            outcome=outcome,
            offset=offset,
        )
    ).parsed

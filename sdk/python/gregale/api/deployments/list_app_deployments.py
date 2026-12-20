import datetime
from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.deployment_list_response import DeploymentListResponse
from ...models.list_app_deployments_status import ListAppDeploymentsStatus
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    limit: int | Unset = 50,
    commit_sha: str | Unset = UNSET,
    status: ListAppDeploymentsStatus | Unset = UNSET,
    environment: str | Unset = UNSET,
    since: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    before: datetime.datetime | str | Unset = UNSET,
    snapshot: str | Unset = UNSET,
    include_production_graph: bool | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["limit"] = limit

    params["commit_sha"] = commit_sha

    json_status: str | Unset = UNSET
    if not isinstance(status, Unset):
        json_status = status

    params["status"] = json_status

    params["environment"] = environment

    json_since: str | Unset = UNSET
    if not isinstance(since, Unset):
        json_since = since.isoformat()
    params["since"] = json_since

    json_until: str | Unset = UNSET
    if not isinstance(until, Unset):
        json_until = until.isoformat()
    params["until"] = json_until

    json_before: str | Unset = UNSET
    if isinstance(before, str):
        json_before = before
    elif not isinstance(before, Unset):
        json_before = before.isoformat()
    params["before"] = json_before

    params["snapshot"] = snapshot

    params["include_production_graph"] = include_production_graph

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/deployments".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DeploymentListResponse | Problem | None:
    if response.status_code == 200:
        response_200 = DeploymentListResponse.from_dict(response.json())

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
) -> Response[DeploymentListResponse | Problem]:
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
    limit: int | Unset = 50,
    commit_sha: str | Unset = UNSET,
    status: ListAppDeploymentsStatus | Unset = UNSET,
    environment: str | Unset = UNSET,
    since: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    before: datetime.datetime | str | Unset = UNSET,
    snapshot: str | Unset = UNSET,
    include_production_graph: bool | Unset = UNSET,
) -> Response[DeploymentListResponse | Problem]:
    """List deployments for an app.

     Newest first for the app identified by `slug`, ordered by creation
    time and then deployment ID, both descending. Pass `next_cursor` as
    `before` to include ties. A legacy timestamp excludes the entire
    timestamp from the next page. Unknown or
    cross-account app slugs return the same IDOR-safe 404 surface as the
    other app-scoped endpoints.
    Cleared deployments are omitted; their audit records are kept.
    Filters combine with AND before pagination. Specify each at most
    once and repeat the same selection with every snapshot. Status is
    evaluated on each read. Time bounds are inclusive and since must
    be at or before until. Time-filtered results preserve fractional
    seconds in created_at.

    Args:
        slug (str):
        limit (int | Unset):  Default: 50.
        commit_sha (str | Unset):
        status (ListAppDeploymentsStatus | Unset):
        environment (str | Unset):
        since (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        before (datetime.datetime | str | Unset):
        snapshot (str | Unset):
        include_production_graph (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentListResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        limit=limit,
        commit_sha=commit_sha,
        status=status,
        environment=environment,
        since=since,
        until=until,
        before=before,
        snapshot=snapshot,
        include_production_graph=include_production_graph,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 50,
    commit_sha: str | Unset = UNSET,
    status: ListAppDeploymentsStatus | Unset = UNSET,
    environment: str | Unset = UNSET,
    since: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    before: datetime.datetime | str | Unset = UNSET,
    snapshot: str | Unset = UNSET,
    include_production_graph: bool | Unset = UNSET,
) -> DeploymentListResponse | Problem | None:
    """List deployments for an app.

     Newest first for the app identified by `slug`, ordered by creation
    time and then deployment ID, both descending. Pass `next_cursor` as
    `before` to include ties. A legacy timestamp excludes the entire
    timestamp from the next page. Unknown or
    cross-account app slugs return the same IDOR-safe 404 surface as the
    other app-scoped endpoints.
    Cleared deployments are omitted; their audit records are kept.
    Filters combine with AND before pagination. Specify each at most
    once and repeat the same selection with every snapshot. Status is
    evaluated on each read. Time bounds are inclusive and since must
    be at or before until. Time-filtered results preserve fractional
    seconds in created_at.

    Args:
        slug (str):
        limit (int | Unset):  Default: 50.
        commit_sha (str | Unset):
        status (ListAppDeploymentsStatus | Unset):
        environment (str | Unset):
        since (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        before (datetime.datetime | str | Unset):
        snapshot (str | Unset):
        include_production_graph (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentListResponse | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        limit=limit,
        commit_sha=commit_sha,
        status=status,
        environment=environment,
        since=since,
        until=until,
        before=before,
        snapshot=snapshot,
        include_production_graph=include_production_graph,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 50,
    commit_sha: str | Unset = UNSET,
    status: ListAppDeploymentsStatus | Unset = UNSET,
    environment: str | Unset = UNSET,
    since: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    before: datetime.datetime | str | Unset = UNSET,
    snapshot: str | Unset = UNSET,
    include_production_graph: bool | Unset = UNSET,
) -> Response[DeploymentListResponse | Problem]:
    """List deployments for an app.

     Newest first for the app identified by `slug`, ordered by creation
    time and then deployment ID, both descending. Pass `next_cursor` as
    `before` to include ties. A legacy timestamp excludes the entire
    timestamp from the next page. Unknown or
    cross-account app slugs return the same IDOR-safe 404 surface as the
    other app-scoped endpoints.
    Cleared deployments are omitted; their audit records are kept.
    Filters combine with AND before pagination. Specify each at most
    once and repeat the same selection with every snapshot. Status is
    evaluated on each read. Time bounds are inclusive and since must
    be at or before until. Time-filtered results preserve fractional
    seconds in created_at.

    Args:
        slug (str):
        limit (int | Unset):  Default: 50.
        commit_sha (str | Unset):
        status (ListAppDeploymentsStatus | Unset):
        environment (str | Unset):
        since (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        before (datetime.datetime | str | Unset):
        snapshot (str | Unset):
        include_production_graph (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentListResponse | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        limit=limit,
        commit_sha=commit_sha,
        status=status,
        environment=environment,
        since=since,
        until=until,
        before=before,
        snapshot=snapshot,
        include_production_graph=include_production_graph,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    limit: int | Unset = 50,
    commit_sha: str | Unset = UNSET,
    status: ListAppDeploymentsStatus | Unset = UNSET,
    environment: str | Unset = UNSET,
    since: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    before: datetime.datetime | str | Unset = UNSET,
    snapshot: str | Unset = UNSET,
    include_production_graph: bool | Unset = UNSET,
) -> DeploymentListResponse | Problem | None:
    """List deployments for an app.

     Newest first for the app identified by `slug`, ordered by creation
    time and then deployment ID, both descending. Pass `next_cursor` as
    `before` to include ties. A legacy timestamp excludes the entire
    timestamp from the next page. Unknown or
    cross-account app slugs return the same IDOR-safe 404 surface as the
    other app-scoped endpoints.
    Cleared deployments are omitted; their audit records are kept.
    Filters combine with AND before pagination. Specify each at most
    once and repeat the same selection with every snapshot. Status is
    evaluated on each read. Time bounds are inclusive and since must
    be at or before until. Time-filtered results preserve fractional
    seconds in created_at.

    Args:
        slug (str):
        limit (int | Unset):  Default: 50.
        commit_sha (str | Unset):
        status (ListAppDeploymentsStatus | Unset):
        environment (str | Unset):
        since (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        before (datetime.datetime | str | Unset):
        snapshot (str | Unset):
        include_production_graph (bool | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentListResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            limit=limit,
            commit_sha=commit_sha,
            status=status,
            environment=environment,
            since=since,
            until=until,
            before=before,
            snapshot=snapshot,
            include_production_graph=include_production_graph,
        )
    ).parsed

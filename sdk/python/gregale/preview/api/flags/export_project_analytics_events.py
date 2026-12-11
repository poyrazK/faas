import datetime
from http import HTTPStatus
from typing import Any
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
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_from_: str | Unset = UNSET
    if not isinstance(from_, Unset):
        json_from_ = from_.isoformat()
    params["from"] = json_from_

    json_until: str | Unset = UNSET
    if not isinstance(until, Unset):
        json_until = until.isoformat()
    params["until"] = json_until

    params["event"] = event

    params["cursor"] = cursor

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/projects/{slug}/environments/{environment}/insights/export".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Problem | None:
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


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Problem]:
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
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> Response[Problem]:
    """Download the environment's raw analytics events.

     Read-only. One NDJSON page of up to 10,000 events, oldest id first, within the plan's analytics
    retention. A full page names the next cursor in the X-Gregale-Next-Cursor header.

    Args:
        slug (str):
        environment (str):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        event (str | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        from_=from_,
        until=until,
        event=event,
        cursor=cursor,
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
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> Problem | None:
    """Download the environment's raw analytics events.

     Read-only. One NDJSON page of up to 10,000 events, oldest id first, within the plan's analytics
    retention. A full page names the next cursor in the X-Gregale-Next-Cursor header.

    Args:
        slug (str):
        environment (str):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        event (str | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        client=client,
        from_=from_,
        until=until,
        event=event,
        cursor=cursor,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> Response[Problem]:
    """Download the environment's raw analytics events.

     Read-only. One NDJSON page of up to 10,000 events, oldest id first, within the plan's analytics
    retention. A full page names the next cursor in the X-Gregale-Next-Cursor header.

    Args:
        slug (str):
        environment (str):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        event (str | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        from_=from_,
        until=until,
        event=event,
        cursor=cursor,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    from_: datetime.datetime | Unset = UNSET,
    until: datetime.datetime | Unset = UNSET,
    event: str | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> Problem | None:
    """Download the environment's raw analytics events.

     Read-only. One NDJSON page of up to 10,000 events, oldest id first, within the plan's analytics
    retention. A full page names the next cursor in the X-Gregale-Next-Cursor header.

    Args:
        slug (str):
        environment (str):
        from_ (datetime.datetime | Unset):
        until (datetime.datetime | Unset):
        event (str | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            from_=from_,
            until=until,
            event=event,
            cursor=cursor,
        )
    ).parsed

from typing import Literal

VisualCheckPagePicturesItem = Literal["after", "before", "difference"]

VISUAL_CHECK_PAGE_PICTURES_ITEM_VALUES: set[VisualCheckPagePicturesItem] = {
    "after",
    "before",
    "difference",
}


def check_visual_check_page_pictures_item(value: str) -> VisualCheckPagePicturesItem:
    if value in VISUAL_CHECK_PAGE_PICTURES_ITEM_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {VISUAL_CHECK_PAGE_PICTURES_ITEM_VALUES!r}")

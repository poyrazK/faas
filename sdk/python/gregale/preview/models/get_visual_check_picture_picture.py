from typing import Literal

GetVisualCheckPicturePicture = Literal["after", "before", "difference"]

GET_VISUAL_CHECK_PICTURE_PICTURE_VALUES: set[GetVisualCheckPicturePicture] = {
    "after",
    "before",
    "difference",
}


def check_get_visual_check_picture_picture(value: str) -> GetVisualCheckPicturePicture:
    if value in GET_VISUAL_CHECK_PICTURE_PICTURE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_VISUAL_CHECK_PICTURE_PICTURE_VALUES!r}")

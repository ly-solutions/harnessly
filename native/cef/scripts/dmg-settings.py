import plistlib
from pathlib import Path

application = Path(defines["app"])
with (application / "Contents" / "Info.plist").open("rb") as f:
    resource = Path(plistlib.load(f)["CFBundleIconFile"])
if not resource.suffix:
    resource = resource.with_suffix(".icns")

files = [(str(application), "Harnessly.app")]
symlinks = {"Программы": "/Applications"}
hide_extensions = ["Harnessly.app"]
icon = str(application / "Contents" / "Resources" / resource)
background = defines["background"]
format = "UDZO"
window_rect = ((160, 140), (640, 400))
show_status_bar = False
show_toolbar = False
show_tab_view = False
show_pathbar = False
show_sidebar = False
default_view = "icon-view"
icon_size = 128
icon_locations = {"Harnessly.app": (158, 192), "Программы": (482, 192)}

# Copyright 2024 The Kubernetes Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""MkDocs hook that hides the table of contents and navigation on the docs
landing page.

README.md is reused as the documentation homepage, but it is also rendered by
GitHub, which turns a page-level YAML front matter block into a metadata box at
the top of the README. To keep that front matter out of the README we set the
``hide`` meta here instead, so MkDocs Material still hides the ToC and
navigation on the landing page while GitHub renders a clean README.
"""


def on_page_markdown(markdown, *, page, config, files):
    if page.file.src_uri == "README.md":
        page.meta["hide"] = ["toc", "navigation"]
    return markdown

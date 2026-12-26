# Changelog

This project follows [Semantic Versioning](https://semver.org).

## Unreleased

First version.

- The storage page sizes the audit log as go-x's audit chain does: the length
  of each stored column, summed. The size is an estimate. It leaves out indexes
  and free space in the database file. The total and the cleanup preview use the
  same measure, so a preview is never larger than the total. The count of events
  is exact.

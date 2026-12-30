# CSV acceptance changes when diagnostic checks move

In examples/coding, inserting a passing diagnostic between the CSV and
compatibility results can make the offline demo reject an expected regression.
It can also make the application misinterpret the independent test command's
exit status.

Make both decisions independent of report order. Require a passing TestCSV
and the expected TestCompatibility verdict. Missing required results must
not count as a match. Keep unexpected regressions visible and preserve
the existing command output and error handling for actual runner failures.
Keep the change in the example application. Do not change the SDK, test
fixtures or public tests.

Run the existing tests with `go test ./examples/coding`.

# TestFlagsAnalyticsLoad — scale (go test -v output)

```
journeys: target=https://api.gregale.dev apps=gregale.dev run=hu7k8a tier=full cli=/Users/poyrazk/.cache/gregale-e2e/cli/v0.1.18-rc.415-darwin-arm64/gregale
=== RUN   TestFlagsAnalyticsLoad
    flags_load_test.go:45: $ gregale flag list --project e2ej-hu7k8a-no-such-project  -> exit 4 in 905ms
journeys: account <owner email> plan=scale apps=97/100; running up to 3 test apps at once
=== RUN   TestFlagsAnalyticsLoad/deploy_project
    flags_experiments_test.go:139: $ gregale deploy --project --project-slug e2ej-hu7k8a-flagsload --path $TMPDIR/TestFlagsAnalyticsLoaddeploy_project3648676818/001 --wait --timeout 20m0s --yes  -> exit 0 in 51.92s
    flags_experiments_test.go:146: $ gregale app e2ej-hu7k8a-flagsload-web --no-require-authn  -> exit 0 in 1.098s
    flags_experiments_test.go:148: e2ej-hu7k8a-flagsload-web serving after 641ms
=== RUN   TestFlagsAnalyticsLoad/verified_customers
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-0 --name E2E flags customer 0  -> exit 0 in 642ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-0 --name e2ej-flags-customer-0  -> exit 0 in 687ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 7ea14a90-c60e-4209-b1ce-f2e9495e8f3b --consumer-id c1104aaf-31fd-4d2c-ad6b-c11bca672a44  -> exit 0 in 862ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web c1104aaf-31fd-4d2c-ad6b-c11bca672a44 --name e2ej-hu7k8a-flags-node-key-0 --scopes read  -> exit 0 in 618ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-1 --name E2E flags customer 1  -> exit 0 in 580ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-1 --name e2ej-flags-customer-1  -> exit 0 in 604ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 3e70492d-2bbf-4da4-9701-999b8c36ff3c --consumer-id 8c606eba-8276-4037-bc87-c9e1351e7616  -> exit 0 in 548ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 8c606eba-8276-4037-bc87-c9e1351e7616 --name e2ej-hu7k8a-flags-node-key-1 --scopes read  -> exit 0 in 587ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-2 --name E2E flags customer 2  -> exit 0 in 560ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-2 --name e2ej-flags-customer-2  -> exit 0 in 603ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 2f1574e9-ba7a-4ccf-b685-7e0668ea89e2 --consumer-id 6765f6a2-d6ab-4f48-83eb-4bad1c5e36ae  -> exit 0 in 573ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 6765f6a2-d6ab-4f48-83eb-4bad1c5e36ae --name e2ej-hu7k8a-flags-node-key-2 --scopes read  -> exit 0 in 574ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-3 --name E2E flags customer 3  -> exit 0 in 575ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-3 --name e2ej-flags-customer-3  -> exit 0 in 648ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 4e76e91d-4273-40aa-b838-95caa1dc0f7b --consumer-id cb84a031-265f-4ace-8700-6792ac9f0ddf  -> exit 0 in 843ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web cb84a031-265f-4ace-8700-6792ac9f0ddf --name e2ej-hu7k8a-flags-node-key-3 --scopes read  -> exit 0 in 564ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-4 --name E2E flags customer 4  -> exit 0 in 546ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-4 --name e2ej-flags-customer-4  -> exit 0 in 585ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id c38e78d6-8f8f-4756-a923-9beae6b8d99c --consumer-id b62a69fe-4d30-4793-9939-07afe7d2db30  -> exit 0 in 581ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web b62a69fe-4d30-4793-9939-07afe7d2db30 --name e2ej-hu7k8a-flags-node-key-4 --scopes read  -> exit 0 in 760ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-5 --name E2E flags customer 5  -> exit 0 in 591ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-5 --name e2ej-flags-customer-5  -> exit 0 in 581ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id cc413587-92bd-4621-acd5-e70877bdff48 --consumer-id ee08243f-41c1-45b1-8f52-de586788cffa  -> exit 0 in 626ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web ee08243f-41c1-45b1-8f52-de586788cffa --name e2ej-hu7k8a-flags-node-key-5 --scopes read  -> exit 0 in 729ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-6 --name E2E flags customer 6  -> exit 0 in 572ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-6 --name e2ej-flags-customer-6  -> exit 0 in 591ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 9926b595-3fcf-4ce1-9f4b-d738f65e362c --consumer-id 288487e1-0ca4-43b7-96b7-471e3fc8f4ce  -> exit 0 in 585ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 288487e1-0ca4-43b7-96b7-471e3fc8f4ce --name e2ej-hu7k8a-flags-node-key-6 --scopes read  -> exit 0 in 557ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-7 --name E2E flags customer 7  -> exit 0 in 559ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-7 --name e2ej-flags-customer-7  -> exit 0 in 584ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 20d80f1e-1111-4960-9b63-57c6f54d450c --consumer-id 24e7f2a6-9b63-47ba-b42c-91bc8df7488b  -> exit 0 in 569ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 24e7f2a6-9b63-47ba-b42c-91bc8df7488b --name e2ej-hu7k8a-flags-node-key-7 --scopes read  -> exit 0 in 560ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-8 --name E2E flags customer 8  -> exit 0 in 533ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-8 --name e2ej-flags-customer-8  -> exit 0 in 801ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id d239b00b-c8af-46f3-a206-ee316e64ca8a --consumer-id c785ac20-1ed5-43cc-8783-1087340cedb0  -> exit 0 in 590ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web c785ac20-1ed5-43cc-8783-1087340cedb0 --name e2ej-hu7k8a-flags-node-key-8 --scopes read  -> exit 0 in 778ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-9 --name E2E flags customer 9  -> exit 0 in 617ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-9 --name e2ej-flags-customer-9  -> exit 0 in 589ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 3339c9c0-4da3-4cb6-b22a-1acc2fcfc513 --consumer-id 4363dd03-8673-45bd-81b8-9349805415c3  -> exit 0 in 591ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 4363dd03-8673-45bd-81b8-9349805415c3 --name e2ej-hu7k8a-flags-node-key-9 --scopes read  -> exit 0 in 561ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-10 --name E2E flags customer 10  -> exit 0 in 782ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-10 --name e2ej-flags-customer-10  -> exit 0 in 587ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 3da9dcb2-c1ad-4a99-939c-4c5e3e812191 --consumer-id 3b1f1614-47aa-4dca-b836-b5eb0ef87f20  -> exit 0 in 578ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 3b1f1614-47aa-4dca-b836-b5eb0ef87f20 --name e2ej-hu7k8a-flags-node-key-10 --scopes read  -> exit 0 in 549ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-11 --name E2E flags customer 11  -> exit 0 in 552ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-11 --name e2ej-flags-customer-11  -> exit 0 in 591ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 7ad1e90d-093c-4a16-b717-7b85917311e6 --consumer-id 9684d855-6bfc-46da-bd19-509e9718007e  -> exit 0 in 577ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 9684d855-6bfc-46da-bd19-509e9718007e --name e2ej-hu7k8a-flags-node-key-11 --scopes read  -> exit 0 in 573ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-12 --name E2E flags customer 12  -> exit 0 in 562ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-12 --name e2ej-flags-customer-12  -> exit 0 in 572ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id c0d4342e-6330-4242-82fe-a3ee41f0def7 --consumer-id 207af14d-961d-4983-b5b7-c9af1ae7f3fb  -> exit 0 in 556ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 207af14d-961d-4983-b5b7-c9af1ae7f3fb --name e2ej-hu7k8a-flags-node-key-12 --scopes read  -> exit 0 in 566ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-13 --name E2E flags customer 13  -> exit 0 in 561ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-13 --name e2ej-flags-customer-13  -> exit 0 in 571ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id b5934139-c250-4a70-9a1b-c7f0c9fa6e8e --consumer-id 6f4d8fea-b640-4332-8873-e401f1e49e4c  -> exit 0 in 560ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 6f4d8fea-b640-4332-8873-e401f1e49e4c --name e2ej-hu7k8a-flags-node-key-13 --scopes read  -> exit 0 in 571ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-14 --name E2E flags customer 14  -> exit 0 in 808ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-14 --name e2ej-flags-customer-14  -> exit 0 in 679ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 21af8659-a8b2-4a14-a1a0-7324c11fe17b --consumer-id 53ced174-c5ea-4d97-aee8-5525b4ff372c  -> exit 0 in 587ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web 53ced174-c5ea-4d97-aee8-5525b4ff372c --name e2ej-hu7k8a-flags-node-key-14 --scopes read  -> exit 0 in 563ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-15 --name E2E flags customer 15  -> exit 0 in 552ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7k8a-flagsload-web --external-ref e2ej-flags-customer-15 --name e2ej-flags-customer-15  -> exit 0 in 568ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id cda2137d-65fd-4828-bffc-32df20bc3a0c --consumer-id b35581fb-4074-48b0-a8c8-5c81de860bdb  -> exit 0 in 551ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7k8a-flagsload-web b35581fb-4074-48b0-a8c8-5c81de860bdb --name e2ej-hu7k8a-flags-node-key-15 --scopes read  -> exit 0 in 555ms
    flags_experiments_test.go:181: a consumer key carries its verified customer after 184ms
=== RUN   TestFlagsAnalyticsLoad/create_variant_flag
    flags_experiments_test.go:198: $ gregale flag create checkout --variants legacy,new --owner e2e-journeys --project e2ej-hu7k8a-flagsload  -> exit 0 in 762ms
    flags_experiments_test.go:199: $ gregale flag rollout set checkout 100 --project e2ej-hu7k8a-flagsload  -> exit 0 in 779ms
=== RUN   TestFlagsAnalyticsLoad/scale_out
    flags_load_test.go:163: $ gregale app scale e2ej-hu7k8a-flagsload-web --max-concurrency 20  -> exit 0 in 646ms
    flags_load_test.go:169: $ gregale app scale e2ej-hu7k8a-flagsload-web --min 4  -> exit 0 in 569ms
=== RUN   TestFlagsAnalyticsLoad/runtime_reads
    flags_load_test.go:236: $ gregale flag rollout set checkout 50 --project e2ej-hu7k8a-flagsload  -> exit 0 in 1.229s
    flags_load_test.go:238: $ gregale --json flag get --project e2ej-hu7k8a-flagsload  -> exit 0 in 628ms
    flags_load_test.go:264: runtime reads: 40083 requests from 4 instances, status map[200:40083], p95 278.995167ms, slowest instance to version 3: 1s, SDK dropped 337 of 40083 tracked
=== RUN   TestFlagsAnalyticsLoad/ingest_at_limit
    flags_load_test.go:365: $ gregale --json insight key create e2e-load --project e2ej-hu7k8a-flagsload  -> exit 0 in 584ms
    flags_load_test.go:368: ingest at the limit: {Batches:1200 RatePerSec:19.942030649701493 Status:map[200:1200] Errors:0 Accepted:120000 Dropped:0 RetryAfter:0 IngestLimited:0 AcceptedRate:19.942030649701493}
=== RUN   TestFlagsAnalyticsLoad/ingest_above_limit
    flags_load_test.go:385: ingest above the limit: {Batches:1932 RatePerSec:152.4255324325603 Status:map[200:288 429:1644] Errors:0 Accepted:28800 Dropped:0 RetryAfter:1644 IngestLimited:1644 AcceptedRate:22.721818499263648}
=== RUN   TestFlagsAnalyticsLoad/counts_match
    flags_load_test.go:421: $ gregale --json insight event list load_ingest --from 1d --project e2ej-hu7k8a-flagsload  -> exit 0 in 734ms
    flags_load_test.go:420: load_ingest series counts every accepted event after 734ms
    flags_load_test.go:432: $ gregale insight export --event load_ingest --output $TMPDIR/TestFlagsAnalyticsLoadcounts_match3242452861/001/events.ndjson --project e2ej-hu7k8a-flagsload  -> exit 0 in 10.301s
    flags_load_test.go:421: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7k8a-flagsload  -> exit 0 in 565ms
    flags_load_test.go:420: checkout_viewed series counts every accepted event after 565ms
    flags_load_test.go:432: $ gregale insight export --event checkout_viewed --output $TMPDIR/TestFlagsAnalyticsLoadcounts_match3242452861/002/events.ndjson --project e2ej-hu7k8a-flagsload  -> exit 1 in 2.557s
    flags_load_test.go:432: export checkout_viewed: Analytics export failed (invalid_request): write $TMPDIR/TestFlagsAnalyticsLoadcounts_match3242452861/002/events.ndjson: no space left on device
=== RUN   TestFlagsAnalyticsLoad/quota_drops
    flags_load_test.go:488: 4494675 events left of the 5000000 monthly quota; quota_drops runs on an account with at most 150000 left (a Hobby account)
=== RUN   TestFlagsAnalyticsLoad/write_evidence
    flags_load_test.go:525: flags and analytics load result:
        {
          "instances_seen": 4,
          "runtime_reads": {
            "requests": 40083,
            "status": {
              "200": 40083
            },
            "transport_errors": 0,
            "p50_ms": 223,
            "p95_ms": 278,
            "p99_ms": 2288,
            "tracked": 40083,
            "sdk_dropped": 337,
            "old_config_version": 2,
            "new_config_version": 3,
            "slowest_instance_to_new_version": "1s",
            "instances_stale_after_bound": 0
          },
          "ingest_at_limit": {
            "batches": 1200,
            "sent_per_second": 19.942030649701493,
            "status": {
              "200": 1200
            },
            "transport_errors": 0,
            "events_accepted": 120000,
            "events_dropped": 0,
            "429_with_retry_after": 0,
            "429_ingest_limit": 0,
            "accepted_batches_per_second": 19.942030649701493
          },
          "ingest_above_limit": {
            "batches": 1932,
            "sent_per_second": 152.4255324325603,
            "status": {
              "200": 288,
              "429": 1644
            },
            "transport_errors": 0,
            "events_accepted": 28800,
            "events_dropped": 0,
            "429_with_retry_after": 1644,
            "429_ingest_limit": 1644,
            "accepted_batches_per_second": 22.721818499263648
          },
          "counts": {
            "load_ingest": [
              148800,
              148800,
              148800
            ]
          }
        }
=== NAME  TestFlagsAnalyticsLoad
    flags_export_test.go:58: $ gregale insight key delete 0c3b0430-1533-4fce-bd6c-4bc6bd30937f --project e2ej-hu7k8a-flagsload  -> exit 0 in 555ms
    flags_load_test.go:50: $ gregale project delete e2ej-hu7k8a-flagsload --yes  -> exit 0 in 826ms
    function_calls_test.go:102: $ gregale app delete e2ej-hu7k8a-flagsload-web --yes  -> exit 0 in 608ms
--- FAIL: TestFlagsAnalyticsLoad (371.18s)
    --- PASS: TestFlagsAnalyticsLoad/deploy_project (53.72s)
    --- PASS: TestFlagsAnalyticsLoad/verified_customers (39.80s)
    --- PASS: TestFlagsAnalyticsLoad/create_variant_flag (1.70s)
    --- PASS: TestFlagsAnalyticsLoad/scale_out (1.68s)
    --- PASS: TestFlagsAnalyticsLoad/runtime_reads (180.08s)
    --- PASS: TestFlagsAnalyticsLoad/ingest_at_limit (60.76s)
    --- PASS: TestFlagsAnalyticsLoad/ingest_above_limit (12.68s)
    --- FAIL: TestFlagsAnalyticsLoad/counts_match (14.80s)
    --- SKIP: TestFlagsAnalyticsLoad/quota_drops (1.18s)
    --- PASS: TestFlagsAnalyticsLoad/write_evidence (0.01s)
FAIL
```

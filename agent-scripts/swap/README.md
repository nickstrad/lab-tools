# swap-history

Answers one question: `free` shows swap in use while RAM is plentiful. Is memory short now, or is that swap left over from earlier?

## Run

```sh
bash agent-scripts/swap/swap-history.sh
```

## Visual

```text
 BEFORE                         AFTER (pswpout = 11231 pages once)
 RAM                            RAM
 +---------------------------+  +---------------------------+
 | active pages              |  | active pages              |
 | cold anonymous pages  ----+> | page cache (file data)    |
 | free                      |  |   grows in the freed RAM  |
 +---------------------------+  +---------------------------+
                                SWAP (4095 MiB total)
                                +---------------------------+
                                | cold pages, 43 MiB used   |
                                | stay here: pswpin = 0     |
                                +---------------------------+

 vmstat si/so = pages moving NOW      -> 0 / 0 means no pressure
 swap Used    = pages parked earlier  -> history, not a symptom
```

## Reading the output

- `vm.swappiness: 60` is the kernel setting for how readily it swaps out anonymous pages (memory with no file behind it, such as heap and stacks) instead of dropping page cache (file data cached in RAM). 60 is the default.
- `pswpout 11231` counts pages written to swap since boot. At 4 KiB each that is 43.9 MiB, which matches swap Used of 43 MiB from `free -m`.
- `pswpin 0` means no page has been read back from swap. The swapped pages were cold: nothing needed them again.
- `si` and `so` in `vmstat` are pages swapped in and out per second. All three samples show 0 and 0, so there is no swap pressure now. The first line averages since boot; later lines are live.
- `cache` in `vmstat` is page cache, about 7 GiB here. Freed RAM tends to fill with it, which is why `free` can look small while `available` stays high.

## Takeaway

Swap Used is a record of past pressure, not current pressure. Judge the present by `si`/`so` and `pswpin`, not by the Used column.

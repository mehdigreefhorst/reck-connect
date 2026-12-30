# The Radxa board: which one, what to buy, how to start

Part of #367, see [the plan](several-stations.md). Looked up on 29 Dec 2026. Mehdi has two Radxa boards, both unopened. One becomes the extra station; the other is for his underwater drone and is not part of this. He remembers the name as "Q4". **Nothing is bought or connected.**

## Which board it is

Radxa's [product list](https://docs.radxa.com/en/productlist) has no "Q4". Three products come close:

| | Dragon Q6A (most likely) | Dragon Q8B | CM-Q64 |
|---|---|---|---|
| Order code | starts with `RS701` | starts with `RS782` | not found |
| Looks like | Credit card size, 85 x 56 mm, like a Pi | Bigger, 100 x 75 mm, two network ports | A bare module, 55 x 40 mm, **no ports at all** |
| Processor | Qualcomm QCS6490 | Qualcomm Snapdragon 8cx Gen 3 | Same as Q6A |
| Speed, all cores, against the Pi 5 | 1.5 to 2 times | about 3 times | as the Q6A |
| Neural engine | 12 TOPS | 29 TOPS | 12 TOPS |
| Memory sizes sold | 4, 6, 8, 12, 16 GB | 4, 8, 16, 32 GB | up to 16 GB |
| Fits as a station | Only with 12 GB or more | Yes, with 16 GB or more | Not without a carrier board |

The memory is soldered on and cannot be added. In the order code it is the number after `D`: `RS701-D8J0R44S32Y13W28` is a Q6A with 8 GB, `RS782-D16S32W0` a Q8B with 16 GB. These codes come from Radxa's shop. That the same code is on his box is likely, not checked. [CNX Software's Q8B](https://www.cnx-software.com/2026/11/30/radxa-dragon-q8b-review-a-qualcomm-snapdragon-8cx-gen-3-sbc-tested-with-armbian-ubuntu-26-04/) came in a plastic box with a sticker giving the memory, and with nothing else in it.

Why the Q6A is the first guess: it is the small, cheap one, it is made for camera and robot work, and "Q6A" is nearest in sound. It is a guess until he reads the label.

## How many chats fit

Counted at 0.25 GB per chat (measured on the Pi: 20 Claude processes, 4.5 GB), after keeping 2 GB for the system and 3 GB for one heavy test.

| Memory | Chats beside one heavy test |
|---|---|
| Pi today, 8 GB | 20 open, but it also runs the live services, and swaps 8 GB |
| 6 GB | about 4 |
| 8 GB | about 12 |
| 12 GB | about 28 |
| 16 GB | about 44 |
| 32 GB | more than 100 |

**With 8 GB it is not a much bigger machine than the Pi.** It has the same memory and a faster processor. It would still help, because nothing else runs on it, but it does not give room for many more chats. The estimate is arithmetic, not a test.

## What to buy

Only after the label is read. Shop prices seen on 29 Dec, before shipping and import costs; Radxa's shop in dollars, the Dutch shop Kiwi in euros.

| Part | Dragon Q6A | Dragon Q8B | Price |
|---|---|---|---|
| Power | USB-C adapter that gives **12 V**, 2 A or more (Radxa PD 30W). Many phone chargers have no 12 V | USB-C adapter that gives **20 V**, 3 A (Radxa PD 65W, or a 65 W laptop charger) | $7.90 / $13.90 |
| Storage | NVMe SSD, size **2230** (the short one), 512 GB or more | NVMe SSD, size **2280** (the normal one), 512 GB or more | about 120 to 165 euros for 512 GB |
| Cooling | Heatsink with a small fan | The Q8B heatsink with fan (code AE038) | $4 to $5 for the heatsink |
| Case | Radxa Armor Case 7056A | Radxa MagCase 1082 for Q8B | $4.99 / $9.99 |
| First start | microSD card, 64 GB, and a card reader for the Mac | the same | 27 euros |
| Network | Network cable to the router | the same | a few euros |
| Together, without the board | | | **roughly 170 to 230 euros** |

- **Cooling is not optional.** [One reviewer's Q6A](https://smarthomecircle.com/radxa-dragon-q6a-best-alternative-to-the-raspberry-pi-5) switched itself off without a heatsink under heavy work.
- **Cable, not Wi-Fi.** The Q6A needs loose antennas for Wi-Fi and the Q8B needs an extra Wi-Fi card. A cable is also steadier day and night.
- **Not from the microSD card.** It is only for the first start. Day-and-night work wears a card out and is slow.
- The Q8B heatsink, its case and the European plug for the 30 W adapter were sold out at Radxa's shop. The 512 GB price is from Kiwi; no price for 1 TB was found. Which heatsink fits the Q6A is settled when the board is known.
- Power use: a Q6A about 2 W idle and 6 W busy; a Q8B about 6 W idle and 28 W busy.

## Steps for Mehdi

1. **Read the label**, or send a photo of the box. Do this for both boards.
2. Order the parts for that board.
3. On the Mac, download Radxa's system image for the board ([Q6A](https://docs.radxa.com/en/dragon/q6a/download), [Q8B](https://docs.radxa.com/en/dragon/q8b/download): the file ending in `output_512.img.xz`), and write it to the microSD card with Balena Etcher. This wipes the card.
4. With the power off: heatsink on, SSD in, card in, network cable in the router. Then the power.
5. Find its address in the router's device list and log in from the Mac: `ssh radxa@<address>`, password `radxa`.
6. **Change that password at once** with `passwd`: the default is public.
7. Copy the system from the card to the SSD, take the card out, start again. The exact commands come from us for his board, because the wrong disk name would wipe the wrong disk.
8. Make the user `strijders`, the same name as on the Pi. The paths in Reck depend on it.
9. Install Tailscale and run `sudo tailscale up`; open the link it shows and approve the device.
10. Let the Pi in: add the Pi's public key to `~/.ssh/authorized_keys` there. We give him the line.
11. Say it is on. From there the station takes over, within what he allowed on the decision page.

Not verified: whether Radxa's system has everything Reck needs (user services that keep running after logout). That is the first check of phase 0.

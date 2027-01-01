# Need help sending a payload?

Select **USB permissions…** above, then **Set up udev** to install the RCM rule. NXKit may ask for an administrator password. This option also appears automatically if injection reports a USB access error. For manual setup, use this `udev` rule:

```
# /etc/udev/rules.d/70-switch-rcm.rules
SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="0955", ATTR{idProduct}=="7321", TAG+="uaccess"
```

Run `sudo udevadm control --reload-rules`, then unplug and reconnect the Switch. On systems without desktop `uaccess` support, assign the device to a group and start NXKit from a login session that belongs to that group.

Visit [sending_payload](https://nh-server.github.io/switch-guide/user_guide/sysnand/sending_payload/) for more information about sending payloads.

#include <hdf5.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define CHECK(x) do { if (!(x)) { fprintf(stderr, "failed: %s\n", #x); exit(1); } } while (0)

int main(int argc, char **argv) {
    CHECK(argc == 2);
    hid_t file = H5Fopen(argv[1], H5F_ACC_RDONLY, H5P_DEFAULT);
    const char *paths[] = {"labels", "events", "contiguous"};
    for (int i = 0; i < 3; i++) {
        hid_t ds = H5Dopen2(file, paths[i], H5P_DEFAULT);
        hid_t props = H5Dget_create_plist(ds);
        hid_t type = H5Dget_type(ds);
        hid_t space = H5Dget_space(ds);
        H5D_fill_value_t status;
        CHECK(H5Pfill_value_defined(props, &status) >= 0 && status == H5D_FILL_VALUE_USER_DEFINED);
        hssize_t n = H5Sget_simple_extent_npoints(space);
        CHECK(n == 3 || n == 4);
        if (i == 1) {
            hvl_t values[4] = {0};
            CHECK(H5Dread(ds, type, H5S_ALL, H5S_ALL, 0, values) >= 0);
            for (int j = 0; j < 3; j++) CHECK(values[j].len == 0);
            if (n == 4) CHECK(values[3].len == 1 && *(int *)values[3].p == 42);
            CHECK(H5Treclaim(type, space, 0, values) >= 0);
        } else {
            char *values[4] = {0};
            CHECK(H5Dread(ds, type, H5S_ALL, H5S_ALL, 0, values) >= 0);
            for (int j = 0; j < 3; j++) CHECK(values[j] && !values[j][0]);
            if (n == 4) CHECK(values[3] && !strcmp(values[3], "ok"));
            CHECK(H5Treclaim(type, space, 0, values) >= 0);
        }
        H5Sclose(space);
        H5Tclose(type);
        H5Pclose(props);
        H5Dclose(ds);
    }
    CHECK(H5Fclose(file) >= 0);
    return 0;
}

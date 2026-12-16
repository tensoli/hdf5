#include <hdf5.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define CHECK(x) do { if (!(x)) { fprintf(stderr, "failed: %s\n", #x); exit(1); } } while (0)

static herr_t check_error(unsigned n, const H5E_error2_t *error, void *data) {
    (void)n;
    if (strstr(error->desc, "no write intent on file"))
        *(int *)data = 1;
    return 0;
}

/* Establish the native reader's behavior using only native-written data.
   Leave the first chunk missing, then write the second in full. */
static int native_requires_write(const char *path) {
    hid_t file = H5Fcreate(path, H5F_ACC_EXCL, H5P_DEFAULT, H5P_DEFAULT);
    hid_t type = H5Tcopy(H5T_C_S1);
    CHECK(H5Tset_size(type, H5T_VARIABLE) >= 0);
    hsize_t size = 4, chunk = 2, max = H5S_UNLIMITED;
    hid_t space = H5Screate_simple(1, &size, &max);
    hid_t mem = H5Screate_simple(1, &chunk, NULL);
    hid_t props = H5Pcreate(H5P_DATASET_CREATE);
    const char *rows[] = {"", "ok"};
    CHECK(H5Pset_chunk(props, 1, &chunk) >= 0);
    CHECK(H5Pset_fill_value(props, type, rows) >= 0);
    hid_t ds = H5Dcreate2(file, "labels", type, space, 0, props, 0);
    CHECK(H5Sselect_hyperslab(space, H5S_SELECT_SET, &chunk, NULL, &chunk, NULL) >= 0);
    CHECK(H5Dwrite(ds, type, mem, space, 0, rows) >= 0);
    CHECK(H5Dclose(ds) >= 0 && H5Fclose(file) >= 0);
    CHECK(H5Pclose(props) >= 0 && H5Sclose(mem) >= 0 && H5Sclose(space) >= 0);

    file = H5Fopen(path, H5F_ACC_RDONLY, H5P_DEFAULT);
    ds = H5Dopen2(file, "labels", H5P_DEFAULT);
    CHECK(ds >= 0);
    char *values[4] = {0};
    int needs_write = 0;
    H5E_BEGIN_TRY {
        if (H5Dread(ds, type, H5S_ALL, H5S_ALL, 0, values) < 0) {
            CHECK(H5Ewalk2(H5E_DEFAULT, H5E_WALK_DOWNWARD, check_error, &needs_write) >= 0);
            CHECK(needs_write);
        }
    } H5E_END_TRY;
    if (!needs_write) {
        space = H5Dget_space(ds);
        CHECK(values[0] && !*values[0] && values[3] && !strcmp(values[3], "ok"));
        CHECK(H5Treclaim(type, space, 0, values) >= 0 && H5Sclose(space) >= 0);
    }
    CHECK(H5Tclose(type) >= 0 && H5Dclose(ds) >= 0 && H5Fclose(file) >= 0);
    CHECK(remove(path) == 0);
    return needs_write;
}

int main(int argc, char **argv) {
    CHECK(argc == 2);
    hid_t file = H5Fopen(argv[1], H5F_ACC_RDONLY, H5P_DEFAULT);
    CHECK(file >= 0);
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
        hid_t image = -1;
        if (i == 0 && n == 4 && native_requires_write("control.h5")) {
            puts("Native HDF5 requires write intent for its own sparse string fills; checking labels in memory");
            hid_t access = H5Pcreate(H5P_FILE_ACCESS);
            CHECK(H5Pset_fapl_core(access, 4096, 0) >= 0);
            ssize_t bytes = H5Fget_file_image(file, NULL, 0);
            CHECK(bytes > 0);
            void *buffer = malloc((size_t)bytes);
            CHECK(buffer && H5Fget_file_image(file, buffer, (size_t)bytes) == bytes);
            CHECK(H5Pset_file_image(access, buffer, (size_t)bytes) >= 0);
            free(buffer);
            image = H5Fopen("memory.h5", H5F_ACC_RDWR, access);
            CHECK(image >= 0 && H5Pclose(access) >= 0 && H5Dclose(ds) >= 0);
            ds = H5Dopen2(image, paths[i], H5P_DEFAULT);
        }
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
        if (image >= 0) CHECK(H5Fclose(image) >= 0);
    }
    CHECK(H5Fclose(file) >= 0);
    return 0;
}
